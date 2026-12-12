.PHONY: build test install uninstall

BIN := skill/scripts/bin/llm_search_harness

build:
	mkdir -p skill/scripts/bin
	cd skill/scripts && go build -o bin/llm_search_harness llm_search_harness.go

test:
	cd skill/scripts && go test -v llm_search_harness.go llm_search_harness_test.go

install:
	./install.sh

uninstall:
	./uninstall.sh
