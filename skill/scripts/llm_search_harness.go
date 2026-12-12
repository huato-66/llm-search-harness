package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// llm-search-harness skill: deterministic search orchestration for
// token-efficient local LLM agents (zero LLM calls during retrieval).
// argv[1] uses the format "mode\npayload".
//
// Modes:
//   resolve  payload=<input>                                   → resolved URL (keyword mapping / direct URL) or empty
//   serp     payload=<query>                                   → top results, tab-separated URL<TAB>TITLE<TAB>SNIPPET
//                                                              (Google SERP via the Playwright service = Chrome)
//   best     payload=<query>\n<url>\t<b64(content)>\n...       → rank by query coverage, extractively compress the best, footer
//   digest   payload=<query>\n<url>\t<title>\t<snippet>\n...   → title+snippet digest
//   search   payload=<input> (also used for modeless input)        → standalone end-to-end path:
//                                                              resolve → fetch via Playwright service → best/digest
//
// Empty stdout + exit 0 = no results. Network failure = stderr + exit non-zero.
// stdout is data only; all logs go to stderr.

type KeywordEntry struct {
	Default  string            `json:"default"`
	Sections map[string]string `json:"sections,omitempty"`
	Aliases  []string          `json:"aliases,omitempty"`
}

type KeywordMappingConfig struct {
	Keywords map[string]KeywordEntry `json:"keywords"`
	Version  string                  `json:"version,omitempty"`
}

var keywordEntries map[string]KeywordEntry

// searchEngineKeys: search engine keywords (+ aliases). Fetching their homepages
// directly is rarely useful; route them to SERP even for single-word queries so
// normal search queries containing these words are never hijacked.
var searchEngineKeys = map[string]bool{}

func initKeywordMapping() {
	// "keyword_mapping.json" = tests (cwd=scripts dir);
	// "scripts/keyword_mapping.json" = production (executor sets cmd.Dir=skill dir);
	// exe-dir variants = prebuilt binary run from an arbitrary cwd.
	var searchPaths []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		searchPaths = append(searchPaths, filepath.Join(dir, "keyword_mapping.json"), filepath.Join(dir, "..", "keyword_mapping.json"))
	}
	searchPaths = append(searchPaths, "keyword_mapping.json", "scripts/keyword_mapping.json", "../keyword_mapping.json")
	var filePath string
	for _, p := range searchPaths {
		if _, err := os.Stat(p); err == nil {
			filePath = p
			break
		}
	}
	keywordEntries = make(map[string]KeywordEntry)
	if filePath == "" {
		fmt.Fprintf(os.Stderr, "⚠️  keyword_mapping.json not found, using empty mapping\n")
		return
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "⚠️  Failed to read keyword_mapping.json: %v\n", err)
		return
	}
	var cfg KeywordMappingConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "⚠️  Failed to parse keyword_mapping.json: %v\n", err)
		return
	}
	for k, e := range cfg.Keywords {
		keywordEntries[strings.ToLower(strings.TrimSpace(k))] = e
	}
	// Route search engines (+ aliases) to SERP instead of direct homepage fetch.
	seCanonical := map[string]bool{
		"google": true, "yahoo": true,
		"bing": true, "duckduckgo": true,
	}
	for k, e := range cfg.Keywords {
		key := strings.ToLower(strings.TrimSpace(k))
		if !seCanonical[key] {
			continue
		}
		searchEngineKeys[key] = true
		for _, al := range e.Aliases {
			if a := strings.ToLower(strings.TrimSpace(al)); a != "" {
				searchEngineKeys[a] = true
			}
		}
	}
}

func main() {
	initKeywordMapping()

	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "Usage: %s \"<mode>\\n<payload>\"\n", os.Args[0])
		os.Exit(2)
	}
	mode, payload, found := strings.Cut(os.Args[1], "\n")
	if !found {
		// Modeless input (keyword routing / direct skill call) → standalone search.
		mode = "search"
		payload = os.Args[1]
	}

	switch mode {
	case "resolve":
		if u := resolveInput(strings.TrimSpace(payload)); u != "" {
			fmt.Println(u)
		}
	case "serp":
		q, source, _ := strings.Cut(payload, "\n")
		q = strings.TrimSpace(q)
		var results []serpResult
		if strings.TrimSpace(source) == "ddg" {
			results = ddgSearch(q)
		} else {
			results = googleSearch(q)
		}
		for _, r := range results {
			fmt.Printf("%s\t%s\t%s\n", r.URL, r.Title, r.Snippet)
		}
	case "best":
		fmt.Println(bestResult(payload))
	case "digest":
		fmt.Println(digestResult(payload))
	case "fetch":
		u := resolveInput(strings.TrimSpace(payload))
		if u == "" {
			fmt.Fprintf(os.Stderr, "fetch mode needs a URL or keyword-resolvable input\n")
			os.Exit(2)
		}
		content, ok := fetchFull(u)
		if !ok {
			return // empty stdout + exit 0 = no result
		}
		fmt.Println(content)
		fmt.Println("\n---\nSource: " + u)
	case "search":
		if out := searchResult(strings.TrimSpace(payload)); out != "" {
			fmt.Println(out)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown mode: %s\n", mode)
		os.Exit(2)
	}
}

// --- resolve: direct URL extraction + hierarchical keyword mapping ---

var resolveURLPattern = regexp.MustCompile(`https?://[^\s「」、。！？()（）]+`)

func resolveInput(input string) string {
	for _, match := range resolveURLPattern.FindAllString(input, -1) {
		match = strings.TrimRight(match, ".,;:!?）)」】")
		if u, err := url.Parse(match); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return match
		}
	}
	return expandPartialInput(input)
}

// expandPartialInput mirrors web-scraper's rules (v2.0): partial domains,
// exact keywords with sections, longest-keyword match with generic-keyword
// guards. Returns "" when the input is a plain search query.
func expandPartialInput(input string) string {
	input = strings.TrimSpace(input)
	if input == "" {
		return ""
	}

	// 1. Partial domain (has dots) → prepend https://
	if strings.Contains(input, ".") && !strings.HasPrefix(input, "http") {
		parts := strings.Split(input, ".")
		if len(parts) >= 2 && len(parts[len(parts)-1]) >= 2 {
			domain := "https://" + input
			if u, err := url.Parse(domain); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
				return domain
			}
		}
	}

	lowerInput := strings.ToLower(strings.TrimSpace(input))

	resolveWithSections := func(entry KeywordEntry, baseName string) string {
		if len(entry.Sections) == 0 {
			return entry.Default
		}
		best := entry.Default
		for secKey, secURL := range entry.Sections {
			if secKey == "" {
				continue
			}
			if strings.Contains(lowerInput, secKey) {
				best = secURL
				break
			}
		}
		return best
	}

	// 2. Exact keyword match
	if entry, ok := keywordEntries[lowerInput]; ok {
		if searchEngineKeys[lowerInput] {
			return "" // route search engines to SERP even on exact match
		}
		return resolveWithSections(entry, lowerInput)
	}

	// 3. Longest keyword contained in input, preferring specific keywords
	genericKeywords := map[string]bool{"news": true}
	isSpecificKeyword := func(value string) bool {
		value = strings.TrimSpace(value)
		if value == "" || genericKeywords[value] {
			return false
		}
		return len([]rune(value)) >= 3
	}

	containsSpecificKeyword := false
	for key, entry := range keywordEntries {
		if key == "" || !isSpecificKeyword(key) {
			continue
		}
		if strings.Contains(lowerInput, key) {
			containsSpecificKeyword = true
			break
		}
		for _, al := range entry.Aliases {
			alLower := strings.ToLower(strings.TrimSpace(al))
			if isSpecificKeyword(alLower) && strings.Contains(lowerInput, alLower) {
				containsSpecificKeyword = true
				break
			}
		}
		if containsSpecificKeyword {
			break
		}
	}

	longestKey := ""
	var longestEntry KeywordEntry
	longestSpecificKey := ""
	var longestSpecificEntry KeywordEntry
	for key, entry := range keywordEntries {
		if key == "" {
			continue
		}
		if containsSpecificKeyword && genericKeywords[key] {
			continue
		}
		if strings.Contains(lowerInput, key) {
			if len(key) > len(longestKey) {
				longestKey = key
				longestEntry = entry
			}
			if isSpecificKeyword(key) && len(key) > len(longestSpecificKey) {
				longestSpecificKey = key
				longestSpecificEntry = entry
			}
		}
		for _, al := range entry.Aliases {
			alLower := strings.ToLower(strings.TrimSpace(al))
			if alLower == "" {
				continue
			}
			if containsSpecificKeyword && genericKeywords[alLower] {
				continue
			}
			if strings.Contains(lowerInput, alLower) {
				if len(alLower) > len(longestKey) {
					longestKey = alLower
					longestEntry = entry
				}
				if isSpecificKeyword(alLower) && len(alLower) > len(longestSpecificKey) {
					longestSpecificKey = alLower
					longestSpecificEntry = entry
				}
			}
		}
	}

	if containsSpecificKeyword && longestSpecificKey != "" {
		longestKey = longestSpecificKey
		longestEntry = longestSpecificEntry
	}

	if longestKey != "" {
		if searchEngineKeys[longestKey] {
			return "" // route search engines to SERP even on exact match
		}
		// Resolve directly only when the input is the keyword alone or keyword + section term.
		// Longer sentences that merely mention a mapped keyword should go to SERP.
		residue := strings.TrimSpace(strings.ReplaceAll(lowerInput, longestKey, ""))
		if residue == "" {
			return resolveWithSections(longestEntry, longestKey)
		}
		for secKey := range longestEntry.Sections {
			if secKey != "" && strings.Contains(residue, secKey) {
				return resolveWithSections(longestEntry, longestKey)
			}
		}
	}

	return ""
}

// --- serp: Google SERP via the Playwright service (Chrome) ---

type serpResult struct {
	URL     string
	Title   string
	Snippet string
	Score   int
}

func playwrightURL() string {
	if p := strings.TrimSpace(os.Getenv("PLAYWRIGHT_URL")); p != "" {
		return p
	}
	// The docker-compose hostname 'playwright' does not resolve in standalone local setups.
	// Fall back to localhost when unresolvable; PLAYWRIGHT_URL always takes precedence.
	if _, err := net.LookupHost("playwright"); err == nil {
		return "http://playwright:3001"
	}
	return "http://localhost:3001"
}

// fetchSERP renders a SERP URL through the Playwright service. selector may be
// empty (static-HTML sources). Returns ok=false on any transport/parse failure.
func fetchSERP(serpURL, selector string) (string, bool) {
	reqBody, _ := json.Marshal(map[string]interface{}{
		"url":          serpURL,
		"timeout":      15000,
		"maxHtmlChars": 400000,
	})
	if selector != "" {
		reqBody, _ = json.Marshal(map[string]interface{}{
			"url":             serpURL,
			"timeout":         15000,
			"maxHtmlChars":    400000,
			"waitForSelector": selector,
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", playwrightURL()+"/scrape", strings.NewReader(string(reqBody)))
	if err != nil {
		fmt.Fprintf(os.Stderr, "playwright request build failed: %v\n", err)
		return "", false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "playwright service request failed: %v\n", err)
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		fmt.Fprintf(os.Stderr, "playwright service returned %d: %s\n", resp.StatusCode, strings.TrimSpace(string(body)))
		return "", false
	}
	var pr struct {
		Success bool   `json:"success"`
		HTML    string `json:"html"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		fmt.Fprintf(os.Stderr, "playwright response read failed: %v\n", err)
		return "", false
	}
	if err := json.Unmarshal(body, &pr); err != nil {
		fmt.Fprintf(os.Stderr, "playwright response decode failed: %v\n", err)
		return "", false
	}
	if !pr.Success || strings.TrimSpace(pr.HTML) == "" {
		fmt.Fprintf(os.Stderr, "playwright scrape failed for SERP\n")
		return "", false
	}
	return pr.HTML, true
}

func rankResults(query string, results []serpResult) []serpResult {
	tokens := queryTokens(query)
	for i := range results {
		results[i].Score = coverageScore(tokens, results[i].Title+" "+results[i].Snippet)
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].Score > results[j].Score })
	if len(results) > 5 {
		results = results[:5]
	}
	return results
}

func googleSearch(query string) []serpResult {
	serpURL := "https://www.google.com/search?q=" + url.QueryEscape(query) + "&num=10&hl=ja"
	html, ok := fetchSERP(serpURL, "h3:visible")
	if !ok {
		os.Exit(1) // preserve original hard-failure behavior
	}
	return rankResults(query, parseGoogleResults(html))
}

// ddgSearch uses DuckDuckGo's static HTML endpoint. Its /l/?uddg= links carry
// the real target URL (percent-encoded), unlike Google's rendered layout where
// hrefs are opaque and only the domain is visible as text.
func ddgSearch(query string) []serpResult {
	serpURL := "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query) + "&kl=jp-jp"
	html, ok := fetchSERP(serpURL, "")
	if !ok {
		return nil
	}
	return rankResults(query, parseDDGResults(html))
}

var (
	ddgResultLink = regexp.MustCompile(`(?s)<a[^>]*class="result__a"[^>]*href="[^"]*[?&]uddg=([^"&]+)[^"]*"[^>]*>(.*?)</a>`)
	ddgSnippet    = regexp.MustCompile(`(?s)class="result-snippet"[^>]*>(.*?)</div>`)
)

func parseDDGResults(body string) []serpResult {
	matches := ddgResultLink.FindAllStringSubmatchIndex(body, -1)
	var results []serpResult
	seen := map[string]bool{}
	for i, m := range matches {
		raw, err := url.QueryUnescape(body[m[2]:m[3]])
		if err != nil {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		// Ads and internal redirects (y.js?ad_...) point back at duckduckgo.com;
		// organic uddg links always decode to the external target.
		if strings.Contains(u.Host, "duckduckgo") {
			continue
		}
		if seen[raw] {
			continue
		}
		seen[raw] = true
		title := strings.TrimSpace(googleTagStrip.ReplaceAllString(html.UnescapeString(body[m[4]:m[5]]), ""))
		snippet := ""
		blockStart := m[1]
		blockEnd := len(body)
		if i+1 < len(matches) {
			blockEnd = matches[i+1][0]
		} else if len(body)-blockStart > 3000 {
			blockEnd = blockStart + 3000
		}
		if sm := ddgSnippet.FindStringSubmatch(body[blockStart:blockEnd]); len(sm) > 1 {
			snippet = strings.TrimSpace(googleTagStrip.ReplaceAllString(html.UnescapeString(sm[1]), ""))
		}
		results = append(results, serpResult{URL: raw, Title: title, Snippet: snippet})
	}
	return results
}

var (
	googleH3Link = regexp.MustCompile(`(?s)<h3[^>]*>\s*<a[^>]*href="([^"]*)"[^>]*>(.*?)</a>`)
	googleAWrapH3 = regexp.MustCompile(`(?s)<a[^>]*href="([^"]*)"[^>]*>\s*<h3[^>]*>(.*?)</h3>`)
	googlePlainURL = regexp.MustCompile(`https?://[^\s"<>]+`)
	googleSnips  = []*regexp.Regexp{
		regexp.MustCompile(`(?s)class="VjCZ[^"]*"[^>]*>(.*?)</div>`),
		regexp.MustCompile(`(?s)<span class="a2b"[^>]*>(.*?)</span>`),
		regexp.MustCompile(`(?s)data-sncf="1"[^>]*>(.*?)</div>`),
	}
	googleTagStrip = regexp.MustCompile(`<[^>]*>`)
)

// parseGoogleResults extracts organic results from Google SERP HTML in either
// layout: static (h3 wrapping a href="/url?q=...") or rendered JS DOM (a
// wrapping h3 with opaque aclk hrefs; the real URL appears as plain text in
// the result block). Snippets come from VjCZ / a2b / data-sncf blocks.
func parseGoogleResults(body string) []serpResult {
	type anchor struct {
		start int
		href  string
		title string
	}
	var anchors []anchor
	for _, m := range googleH3Link.FindAllStringSubmatchIndex(body, -1) {
		anchors = append(anchors, anchor{m[0], body[m[2]:m[3]], body[m[4]:m[5]]})
	}
	for _, m := range googleAWrapH3.FindAllStringSubmatchIndex(body, -1) {
		anchors = append(anchors, anchor{m[0], body[m[2]:m[3]], body[m[4]:m[5]]})
	}
	sort.Slice(anchors, func(i, j int) bool { return anchors[i].start < anchors[j].start })

	var results []serpResult
	seen := map[string]bool{}
	for i, a := range anchors {
		blockEnd := len(body)
		if i+1 < len(anchors) {
			blockEnd = anchors[i+1].start
		} else if len(body)-a.start > 3000 {
			blockEnd = a.start + 3000
		}
		block := body[a.start:blockEnd]
		target := decodeGoogleLink(a.href)
		if target == "" {
			target = firstExternalURL(block)
		}
		if target == "" || seen[target] {
			continue
		}
		seen[target] = true
		title := strings.TrimSpace(googleTagStrip.ReplaceAllString(html.UnescapeString(a.title), ""))
		snippet := ""
		for _, re := range googleSnips {
			if sm := re.FindStringSubmatch(block); len(sm) > 1 {
				snippet = strings.TrimSpace(googleTagStrip.ReplaceAllString(html.UnescapeString(sm[1]), ""))
				break
			}
		}
		results = append(results, serpResult{URL: target, Title: title, Snippet: snippet})
	}
	return results
}

// firstExternalURL finds the first plain-text URL in a result block that is not
// a Google-internal resource (rendered SERP hrefs are opaque protobuf links;
// the visible URL text carries the real domain).
func firstExternalURL(block string) string {
	for _, u := range googlePlainURL.FindAllString(block, -1) {
		low := strings.ToLower(u)
		if strings.Contains(low, "google") || strings.Contains(low, "gstatic") ||
			strings.Contains(low, "w3.org") || strings.Contains(low, "schema.org") {
			continue
		}
		return u
	}
	return ""
}

// decodeGoogleLink resolves /url?q=<encoded> redirect links back to targets.
func decodeGoogleLink(href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	if strings.HasPrefix(href, "/url?") {
		u, err := url.Parse("https://www.google.com" + href)
		if err != nil {
			return ""
		}
		if q := u.Query().Get("q"); q != "" {
			if ud, err := url.Parse(q); err == nil && (ud.Scheme == "http" || ud.Scheme == "https") && ud.Host != "" {
				return q
			}
		}
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && !strings.Contains(u.Host, "google.com") {
		return href
	}
	return ""
}

// --- best: rank fetched contents by query coverage, compress the best ---

// payload format: "<query>\n<url>\t<b64content>\n<url>\t<b64content>..."
func bestResult(payload string) string {
	lines := strings.Split(payload, "\n")
	if len(lines) < 2 {
		return ""
	}
	query := lines[0]
	tokens := queryTokens(query)

	type entry struct {
		URL     string
		Content string
		Score   int
	}
	var entries []entry
	for _, line := range lines[1:] {
		urlPart, b64Part, ok := strings.Cut(line, "\t")
		if !ok || urlPart == "" {
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(b64Part)
		if err != nil || strings.TrimSpace(string(decoded)) == "" {
			continue
		}
		entries = append(entries, entry{URL: urlPart, Content: string(decoded), Score: coverageScore(tokens, string(decoded))})
	}
	if len(entries) == 0 {
		return ""
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Score > entries[j].Score })
	best := entries[0]
	return compressContent(best.Content, query) + "\n\n---\nSource: " + best.URL
}

// digestResult formats title+snippet lines when all page fetches failed.
// payload format: "<query>\n<url>\t<title>\t<snippet>\n..."
func digestResult(payload string) string {
	lines := strings.Split(payload, "\n")
	if len(lines) < 2 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Search results (deterministic fallback; page fetch failed):\n")
	for _, line := range lines[1:] {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 2 || parts[0] == "" {
			continue
		}
		l := "- " + parts[1]
		if len(parts) == 3 && parts[2] != "" {
			l += " — " + parts[2]
		}
		b.WriteString(l + "\n  " + parts[0] + "\n")
	}
	return strings.TrimSpace(b.String())
}

// --- search: standalone end-to-end path (keyword routing / direct skill call) ---

// searchResult runs the full deterministic pipeline by itself:
// resolve input → fetch via Playwright service → rank/compress the best.
// Returns "" when nothing could be delivered (exit stays 0).
func searchResult(input string) string {
	if u := resolveInput(input); u != "" {
		if content, ok := fetchFull(u); ok {
			return bestResult(input + "\n" + u + "\t" + base64.StdEncoding.EncodeToString([]byte(content)))
		}
		return ""
	}
	results := ddgSearch(input) // real article URLs; static endpoint
	if len(results) == 0 {
		results = googleSearch(input) // network failure → exit 1
	}
	if len(results) == 0 {
		return ""
	}
	var pairs []string
	for i, r := range results {
		if i >= 3 {
			break
		}
		if content, ok := fetchFull(r.URL); ok {
			pairs = append(pairs, r.URL+"\t"+base64.StdEncoding.EncodeToString([]byte(content)))
		}
	}
	if len(pairs) > 0 {
		return bestResult(input + "\n" + strings.Join(pairs, "\n"))
	}
	return digestResult(input + "\n" + strings.Join(digestLines(results), "\n"))
}

// fetchViaPlaywright fetches one page through the Playwright service (Chrome).
func fetchViaPlaywright(target string) (string, bool) {
	reqBody, _ := json.Marshal(map[string]interface{}{"url": target, "timeout": 15000})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", playwrightURL()+"/scrape", strings.NewReader(string(reqBody)))
	if err != nil {
		return "", false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var pr struct {
		Success     bool   `json:"success"`
		MainContent string `json:"mainContent"`
		Content     string `json:"content"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", false
	}
	if err := json.Unmarshal(body, &pr); err != nil {
		return "", false
	}
	if !pr.Success {
		return "", false
	}
	content := pr.MainContent
	if strings.TrimSpace(content) == "" {
		content = pr.Content
	}
	if strings.TrimSpace(content) == "" {
		return "", false
	}
	return content, true
}

// fetchFull fetches one page through the Playwright service (Chrome) with a
// large HTML window for fetch mode (no compression). Prefers the cleaned
// main-region text, then the serialized HTML stripped to plain text (the 10k
// slices of the text fields miss later sections), then the page text.
func fetchFull(target string) (string, bool) {
	reqBody, _ := json.Marshal(map[string]interface{}{"url": target, "timeout": 15000, "maxHtmlChars": 400000})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "POST", playwrightURL()+"/scrape", strings.NewReader(string(reqBody)))
	if err != nil {
		return "", false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var pr struct {
		Success     bool   `json:"success"`
		MainContent string `json:"mainContent"`
		Content     string `json:"content"`
		HTML        string `json:"html"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", false
	}
	if err := json.Unmarshal(body, &pr); err != nil {
		return "", false
	}
	if !pr.Success {
		return "", false
	}
	content := pr.MainContent
	if strings.TrimSpace(content) == "" {
		content = stripTags(pr.HTML)
	}
	if strings.TrimSpace(content) == "" {
		content = pr.Content
	}
	if strings.TrimSpace(content) == "" {
		return "", false
	}
	return content, true
}

var fetchTagStrip = regexp.MustCompile(`<[^>]*>`)

func stripTags(s string) string {
	s = fetchTagStrip.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func digestLines(results []serpResult) []string {
	var lines []string
	for _, r := range results {
		lines = append(lines, r.URL+"\t"+r.Title+"\t"+r.Snippet)
	}
	return lines
}

// --- extractive compression (applied to LLM-bound content) ---

func positiveIntEnv(name string, def int) int {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// ID-like tokens (CVE IDs and similar identifiers) carry weight 3 in coverage
// scoring and are kept as whole tokens from the query.
var idTokenQueryPattern = regexp.MustCompile(`(?i)\b[a-z]{2,}-\d{2,}-\d+\b`)
var idTokenPattern = regexp.MustCompile(`^[a-z]{2,}-\d{2,}-\d+(-\d+)*$`)

// Short standalone heading lines that mark the informative sections of
// official documents; sentences under these headings get a score boost.
var headingKeywords = map[string]bool{
	"description": true, "details": true, "overview": true, "status": true,
	"mitigation": true, "severity": true, "affected versions": true,
}

// UI chrome words; sentences containing them get a score penalty.
var boilerplateWords = []string{
	"close", "menu", "sign up", "sign in", "log in", "log out", "newsletter",
	"cookie", "subscribe", "unsubscribe", "submit", "preferences", "notification",
	"bug report", "privacy", "terms of service",
}

func tokenWeight(t string) int {
	if idTokenPattern.MatchString(t) {
		return 3
	}
	return 1
}

func isHeadingLine(line string) bool {
	line = strings.ToLower(strings.TrimSpace(line))
	return len([]rune(line)) <= 40 && headingKeywords[line]
}

func boilerplatePenalty(sent string) int {
	lower := strings.ToLower(sent)
	for _, w := range boilerplateWords {
		if strings.Contains(lower, w) {
			return 2
		}
	}
	return 0
}

var sentenceSplitRunes = "。．!?\n"

// compressContent keeps only the sentences most relevant to the query
// (term-overlap extractive selection). Short content passes through unchanged.
func compressContent(content, query string) string {
	tokens := queryTokens(query)
	if len(tokens) == 0 {
		return content
	}
	if utf8.RuneCountInString(content) <= positiveIntEnv("TOKEN_EFFICIENT_COMPRESS_MIN_CHARS", 1200) {
		return content
	}
	maxSentences := positiveIntEnv("TOKEN_EFFICIENT_MAX_SENTENCES", 6)

	// Line-based scoring: heading sections get a boost, UI chrome gets a
	// penalty, so official-document body text outranks nav/boilerplate lines.
	type scoredSentence struct {
		text  string
		score int
	}
	var all []scoredSentence
	boost := 0
	for _, line := range strings.Split(content, "\n") {
		if isHeadingLine(line) {
			boost = 2
		}
		for _, sent := range splitSentences(line) {
			all = append(all, scoredSentence{sent, coverageScore(tokens, sent) + boost - boilerplatePenalty(sent)})
		}
	}
	if len(all) == 0 {
		return content
	}
	idx := make([]int, len(all))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return all[idx[a]].score > all[idx[b]].score })
	kept := map[int]bool{}
	for i := 0; i < len(idx) && i < maxSentences; i++ {
		if all[idx[i]].score > 0 {
			kept[idx[i]] = true
		}
	}
	if len(kept) == 0 {
		return content
	}
	var out []string
	for i := range all {
		if kept[i] {
			out = append(out, all[i].text)
		}
	}
	compressed := strings.Join(out, "\n")
	if utf8.RuneCountInString(compressed) >= utf8.RuneCountInString(content) {
		return content
	}
	return compressed
}

func splitSentences(content string) []string {
	var sentences []string
	current := strings.Builder{}
	for _, r := range content {
		current.WriteRune(r)
		if strings.ContainsRune(sentenceSplitRunes, r) && r != '\n' {
			sent := strings.TrimSpace(current.String())
			if len([]rune(sent)) >= 8 {
				sentences = append(sentences, sent)
			}
			current.Reset()
			continue
		}
		if r == '\n' {
			sent := strings.TrimSpace(current.String())
			sent = strings.TrimSuffix(sent, "\n")
			if len([]rune(sent)) >= 8 {
				sentences = append(sentences, sent)
			}
			current.Reset()
		}
	}
	if sent := strings.TrimSpace(current.String()); len([]rune(sent)) >= 8 {
		sentences = append(sentences, sent)
	}
	return sentences
}

// --- query tokenization & coverage scoring ---

func queryTokens(q string) []string {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	seen := map[string]bool{}
	var tokens []string
	for _, part := range strings.FieldsFunc(q, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
	}) {
		if len([]rune(part)) >= 2 && !seen[part] {
			seen[part] = true
			tokens = append(tokens, part)
		}
	}
	for _, m := range idTokenQueryPattern.FindAllString(q, -1) {
		m = strings.ToLower(m)
		if !seen[m] {
			seen[m] = true
			tokens = append(tokens, m)
		}
	}
	if len([]rune(q)) >= 2 && !seen[q] {
		tokens = append(tokens, q)
	}
	if len(tokens) > 8 {
		tokens = tokens[:8]
	}
	return tokens
}

func coverageScore(tokens []string, content string) int {
	lower := strings.ToLower(content)
	score := 0
	for _, t := range tokens {
		if strings.Contains(lower, t) {
			score += tokenWeight(t)
		}
	}
	return score
}
