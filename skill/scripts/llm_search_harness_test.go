package main

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	// cwd during tests is this scripts dir -> keyword_mapping.json is found.
	initKeywordMapping()
	if len(keywordEntries) == 0 {
		panic("keyword mapping not loaded for tests")
	}
	os.Exit(m.Run())
}

func TestResolveInput(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		// Search engines route to SERP even on exact match
		{"yahoo", ""},
		{"yahoo news", ""},
		{"google news", ""},
		// Long queries mentioning search engines should not be hijacked
		{"Playwright headless Chrome bot detection Google", ""},
		// Non-search-engine keywords resolve directly when standalone or with section
		{"docs", "https://docs.example.com"},
		{"docs api", "https://docs.example.com/api"},
		{"portal", "https://www.example.org"},
		{"portal search", "https://www.example.org/search"},
		// Partial domain takes precedence over keyword
		{"example.org", "https://example.org"},
		// Direct URL inside text, trailing punctuation stripped
		{"check https://example.com/page please", "https://example.com/page"},
		{"https://example.com/a.", "https://example.com/a"},
		// Plain query -> no resolution
		{"latest AI model benchmarks and trends", ""},
		// Long input with only a generic keyword -> no resolution
		{"tell me the latest news about open source LLMs and local inference", ""},
		// Long input with mapped keyword, no section -> no resolution
		{"how to read the docs for configuring systemd timers", ""},
		// Standalone generic keyword resolves directly
		{"news", "https://news.example.com"},
	}
	for _, c := range cases {
		if got := resolveInput(c.in); got != c.want {
			t.Errorf("resolveInput(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDecodeGoogleLink(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"/url?q=https://example.com/article&sa=U&ved=x", "https://example.com/article"},
		{"/url?q=https%3A%2F%2Fexample.com%2Farticle%3Fref%3Dserp&sa=U", "https://example.com/article?ref=serp"},
		{"/url?q=not-a-url&sa=U", ""},
		{"https://example.org/post", "https://example.org/post"},
		{"https://www.google.com/shadow?xr=1", ""},
		{"/search?q=test", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := decodeGoogleLink(c.in); got != c.want {
			t.Errorf("decodeGoogleLink(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Fixture mimics rendered Google SERP structure: h3>a title links followed by
// snippet blocks (VjCZ div / a2b span / data-sncf div).
const googleSERPFixture = `<div class="g">
<h3 class="r"><a href="/url?q=https://example.com/article&amp;sa=U&amp;ved=2">First Result Title</a></h3>
<div class="VjCZ">First result extracted snippet text.</div>
</div>
<div class="g">
<h3 class="r"><a href="https://example.org/post"><span>Second Result Title</span></a></h3>
<span class="a2b">Second result extracted snippet text.</span>
</div>
<div class="g">
<h3 class="r"><a href="/url?q=https%3A%2F%2Fdocs.example.com%2Fwiki%2Fx&amp;sa=U">Third Result Title</a></h3>
<div data-sncf="1">Third result extracted snippet text.</div>
</div>
<a href="https://www.google.com/aclk?sa=L&amp;url=CAESopaque&amp;ved=2"><h3 class="LC20lb">Fourth Result Title</h3><div class="B6NKqd">https://news.example.com › archive</div><div data-sncf="1">Fourth result extracted snippet text.</div></a>
<h3 class="r"><a href="https://www.google.com/search?tbm=n&q=x">skip me</a></h3>`

func TestParseGoogleResults(t *testing.T) {
	results := parseGoogleResults(googleSERPFixture)
	if len(results) != 4 {
		t.Fatalf("got %d results, want 4", len(results))
	}
	want := []serpResult{
		{URL: "https://example.com/article", Title: "First Result Title", Snippet: "First result extracted snippet text."},
		{URL: "https://example.org/post", Title: "Second Result Title", Snippet: "Second result extracted snippet text."},
		{URL: "https://docs.example.com/wiki/x", Title: "Third Result Title", Snippet: "Third result extracted snippet text."},
		{URL: "https://news.example.com", Title: "Fourth Result Title", Snippet: "Fourth result extracted snippet text."},
	}
	for i, w := range want {
		if results[i].URL != w.URL || results[i].Title != w.Title || results[i].Snippet != w.Snippet {
			t.Errorf("result[%d] = %+v, want %+v", i, results[i], w)
		}
	}
}

// ddgSERPFixture mirrors the real html.duckduckgo.com/html layout: result__a
// anchors whose hrefs carry the percent-encoded real URL in the uddg param.
const ddgSERPFixture = `<div class="result__body links_main links_deep">
<h2 class="result__title">
<a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fduckduckgo.com%2Fy.js%3Fad_domain%3Dexample.com%26ad_provider%3Dbingv7aa&rut=aaa">Sponsored Ad Result</a>
</h2>
<div class="result-snippet">This is an ad and must be filtered out.</div>
</div>
<div class="result__body links_main links_deep">
<h2 class="result__title">
<a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fweather.example.com%2Fforecast%2Flondon&rut=abc">London Weather Forecast</a>
</h2>
<div class="result-snippet">Sunny today, high 15C.</div>
</div>
<div class="result__body links_main links_deep">
<h2 class="result__title">
<a rel="nofollow" class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Farticle%3Fref%3Dddg&rut=def">Second Result</a>
</h2>
<div class="result-snippet">Second result description.</div>
</div>`

func TestParseDDGResults(t *testing.T) {
	results := parseDDGResults(ddgSERPFixture)
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2", len(results))
	}
	want := []serpResult{
		{URL: "https://weather.example.com/forecast/london", Title: "London Weather Forecast", Snippet: "Sunny today, high 15C."},
		{URL: "https://example.com/article?ref=ddg", Title: "Second Result", Snippet: "Second result description."},
	}
	for i, w := range want {
		if results[i].URL != w.URL || results[i].Title != w.Title || results[i].Snippet != w.Snippet {
			t.Errorf("result[%d] = %+v, want %+v", i, results[i], w)
		}
	}
}

func TestQueryTokensAndCoverage(t *testing.T) {
	tokens := queryTokens("AI model trends")
	if len(tokens) == 0 {
		t.Fatal("no tokens")
	}
	joined := strings.Join(tokens, ",")
	if !strings.Contains(joined, "model") || !strings.Contains(joined, "trends") {
		t.Errorf("tokens = %v", tokens)
	}
	if coverageScore([]string{"model", "trends"}, "Machine learning trends and AI model comparison") != 2 {
		t.Error("coverage should match both tokens")
	}
	if coverageScore([]string{"model", "trends"}, "Completely unrelated sentence") != 0 {
		t.Error("coverage should be 0")
	}
}

func TestCompressContent(t *testing.T) {
	filler := strings.Repeat("This is an unrelated filler sentence. ", 50) // >1200 runes
	content := "AI model pricing was announced. " + filler + "AI model performance improved significantly. " + filler + "AI model adoption continues to grow. " + filler
	compressed := compressContent(content, "AI model")
	if compressed == content {
		t.Fatal("long content should be compressed")
	}
	if strings.Count(compressed, "\n")+1 > 6 {
		t.Errorf("compression kept %d sentences, want <=6", strings.Count(compressed, "\n")+1)
	}
	for _, line := range strings.Split(compressed, "\n") {
		if !strings.Contains(strings.ToLower(line), "model") {
			t.Errorf("kept line %q does not match query", line)
		}
	}
	// short content passes through unchanged
	short := "Short content."
	if compressContent(short, "AI model") != short {
		t.Error("short content should pass through")
	}
	// long content with no token match passes through
	if compressContent(filler, "AI model") != filler {
		t.Error("no-match content should pass through")
	}
}

func TestBestResult(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	// second entry has higher coverage for the query
	payload := "AI model\nhttps://a.example/\t" + b64(" unrelated text here ") + "\nhttps://b.example/\t" + b64("AI model benchmarks and trends.")
	out := bestResult(payload)
	if !strings.Contains(out, "Source: https://b.example/") {
		t.Errorf("best should be b.example, got:\n%s", out)
	}
	if !strings.Contains(out, "AI model benchmarks and trends.") {
		t.Errorf("best content missing, got:\n%s", out)
	}
	if bestResult("only query") != "" {
		t.Error("payload without entries should return empty")
	}
}

func TestDigestResult(t *testing.T) {
	payload := "AI model\nhttps://a.example/\tFirst Title\tFirst snippet\nhttps://b.example/\tSecond Title\t"
	out := digestResult(payload)
	if !strings.Contains(out, "- First Title — First snippet") {
		t.Errorf("digest missing title+snippet line, got:\n%s", out)
	}
	if !strings.Contains(out, "https://b.example/") {
		t.Errorf("digest missing URL line, got:\n%s", out)
	}
	if !strings.Contains(out, "Search results") {
		t.Errorf("digest missing header, got:\n%s", out)
	}
}

func TestIDTokensAndWeights(t *testing.T) {
	tokens := queryTokens("kernel CVE-2026-98432")
	joined := strings.Join(tokens, ",")
	if !strings.Contains(joined, "cve-2026-98432") {
		t.Errorf("ID token missing: %v", tokens)
	}
	if coverageScore([]string{"cve-2026-98432"}, "This CVE-2026-98432 affects the kernel.") != 3 {
		t.Error("ID token should weigh 3")
	}
	if coverageScore([]string{"kernel"}, "Kernel keeps the weight at 1.") != 1 {
		t.Error("normal token should weigh 1")
	}
}

func TestHeadingBoostAndBoilerplate(t *testing.T) {
	filler := strings.Repeat("This is an unrelated filler sentence. ", 50) // >1200 runes
	content := filler + "\nDescription\nThis vulnerability affects kernel TCP handling and leads to remote code execution.\nYour submission was sent successfully! Close\n" + filler
	out := compressContent(content, "CVE-2026-98432")
	if !strings.Contains(out, "remote code execution") {
		t.Errorf("heading-section sentence should be kept, got:\n%s", out)
	}
	if strings.Contains(out, "Close") {
		t.Errorf("boilerplate sentence should be penalized out, got:\n%s", out)
	}
}

func TestStripTags(t *testing.T) {
	if stripTags("<p>Test&lt;OK&gt;</p>\n\n\n\nLine2") != "Test<OK>\nLine2" {
		t.Error("stripTags output wrong")
	}
}
