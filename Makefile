FUZZ_TIME ?= 30s
FUZZERS = $(shell grep -ho '^func Fuzz[A-Za-z]*' internal/oracle/fuzz_test.go | cut -d' ' -f2)

DRAWS ?= 5

.PHONY: test
test:
	go test -race -run '^(Test_U_|Example|Fuzz)' ./...
	go test -race -run '^(Test_U_|Example)' . -args -workers 4

# These build programs and copies of the module, in temporary directories.
.PHONY: functional
functional:
	go test -tags functional -run '^Test_F_' -timeout 30m .

.PHONY: cover
cover:
	rm -rf cover && mkdir cover
	go test -run '^(Test_U_|Example|Fuzz)' -cover -coverpkg . ./... -args -test.gocoverdir="$(CURDIR)/cover"
	go test -run '^(Test_U_|Example)' -cover -coverpkg . . -args -workers 4 -test.gocoverdir="$(CURDIR)/cover"
	go tool covdata textfmt -pkg github.com/rhizophora/go-dbsp -i cover -o cover.out
	go tool cover -html=cover.out -o cover.html

.PHONY: fuzz
fuzz:
	@for f in $(FUZZERS); do \
		go test -run '^$$' -fuzz "^$$f$$" -fuzztime $(FUZZ_TIME) ./internal/oracle || exit 1; \
	done

.PHONY: bench
bench:
	go test -run '^$$' -bench . -benchmem .

.PHONY: lint
lint:
	golangci-lint run ./...

# The comparison with other engines, see benchmarks/README.md.
.PHONY: campaign
campaign:
	cd benchmarks && rm -rf data && mkdir -p bin && go build -o bin/ ./engine ./campaign ./streams ./plot && bin/streams -draws $(DRAWS)
	cd benchmarks/rust && cargo build --release --locked && cp target/release/engines ../bin/
	cd benchmarks && bin/campaign

# Millions of facts, once the campaign is built. It needs 8 GB of memory.
.PHONY: platform
platform:
	cd benchmarks && rm -rf large && bin/streams -platform -draws 1 -o large && bin/campaign -data large -o platform.txt

# The figures of the README, from the results of the two above.
.PHONY: plot
plot:
	cd benchmarks && bin/plot -o ../res results.txt platform.txt
