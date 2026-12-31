.PHONY: build install install-integrations test test-nolock race e2e conformance bench bench-pruv bench-rescore schemas lint clean

# The version stamped into the binary: sift --version and every manifest's
# sift_version. By default it is `git describe --tags --always --dirty`
# (only v* release tags count), but only when this directory is itself a
# git checkout, so a source archive unpacked inside some other repository
# is not stamped with that repository's version. Without one, or if git
# is unavailable, nothing is injected and the binary keeps its built-in
# 0.1.0-dev, as with a plain go build. Override it on the command line
# (no spaces or quotes): make build VERSION=v0.1.0. A VERSION environment
# variable is ignored. See docs/releasing.md.
ifneq ($(origin VERSION),command line)
override VERSION := $(shell [ -e '$(CURDIR)/.git' ] && git -C '$(CURDIR)' describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null)
endif
GO_LDFLAGS = $(if $(VERSION),-ldflags '-X main.version=$(VERSION)')

build:
	go build $(GO_LDFLAGS) -o bin/sift ./cmd/sift

# Install the sift binary into $(go env GOPATH)/bin (or GOBIN).
install:
	go install $(GO_LDFLAGS) ./cmd/sift

# Install the /sift-audit skill for Claude Code and the sift-audit agent for
# Kiro CLI (user level). Re-run after updating Sift to refresh them.
install-integrations:
	mkdir -p $(HOME)/.claude/skills $(HOME)/.kiro/agents
	rm -rf $(HOME)/.claude/skills/sift-audit
	cp -R integrations/claude-code/skills/sift-audit $(HOME)/.claude/skills/sift-audit
	cp integrations/kiro/agents/sift-audit.json $(HOME)/.kiro/agents/sift-audit.json

test:
	go test ./...

# Run the tests as on a platform without flock (Windows, Solaris, AIX),
# where sift export only supports --dry-run.
test-nolock:
	go test -tags sift_nolock ./...

race:
	go test -race ./...

# Live audit of a fixture repository through a real harness (costs money or
# Kiro credits). Select harnesses with SIFT_E2E_HARNESS, e.g.
# SIFT_E2E_HARNESS=claude-code,kiro make e2e (default: claude-code).
e2e:
	SIFT_E2E=1 go test ./internal/e2e -v -count=1 -timeout 30m

# Live harness conformance suite for every installed adapter: isolation,
# structured output, timeouts, budgets. Costs money (Claude) and Kiro
# credits. See internal/harness/conformance.
conformance:
	SIFT_CONFORMANCE=1 go test ./internal/harness/... -run TestConformance -v -count=1 -timeout 30m

# Live benchmark (docs/benchmark.md): audits every fixture through a real
# harness and scores the findings. Costs money (Claude) or Kiro credits.
# Without BENCH_BUDGET it only prints the cost estimate and spends nothing:
#   make bench                    # estimate only
#   make bench BENCH_BUDGET=52    # run within $52 (the estimate prints this)
# Optional: BENCH_TRIALS=<1-10>, BENCH_FIXTURES=ledger,invoicer, and
# BENCH_UPDATE_BASELINE=1 to rewrite bench/baseline.json. Each is passed
# only when set, so SIFT_BENCH_* values exported in the shell apply to
# every make bench (check for a lingering SIFT_BENCH_UPDATE_BASELINE=1).
# Harness and model: SIFT_BENCH_HARNESS, SIFT_BENCH_MODEL.
bench:
	SIFT_BENCH=1 \
	$(if $(BENCH_BUDGET),SIFT_BENCH_BUDGET_USD='$(BENCH_BUDGET)') \
	$(if $(BENCH_TRIALS),SIFT_BENCH_TRIALS='$(BENCH_TRIALS)') \
	$(if $(BENCH_FIXTURES),SIFT_BENCH_FIXTURES='$(BENCH_FIXTURES)') \
	$(if $(BENCH_UPDATE_BASELINE),SIFT_BENCH_UPDATE_BASELINE='$(BENCH_UPDATE_BASELINE)') \
	go test ./internal/bench -run TestBenchLive -v -count=1 -timeout 6h

# Live benchmark of Pruv alone (docs/benchmark.md, Prepared claims): gives
# it prepared true and false claims and scores what it accepts and rejects.
# Takes the same variables as bench, and only prints the estimate without
# BENCH_BUDGET. BENCH_UPDATE_BASELINE=1 rewrites bench/pruv-baseline.json.
bench-pruv:
	SIFT_BENCH_PRUV=1 \
	$(if $(BENCH_BUDGET),SIFT_BENCH_BUDGET_USD='$(BENCH_BUDGET)') \
	$(if $(BENCH_TRIALS),SIFT_BENCH_TRIALS='$(BENCH_TRIALS)') \
	$(if $(BENCH_FIXTURES),SIFT_BENCH_FIXTURES='$(BENCH_FIXTURES)') \
	$(if $(BENCH_UPDATE_BASELINE),SIFT_BENCH_UPDATE_BASELINE='$(BENCH_UPDATE_BASELINE)') \
	go test ./internal/bench -run TestBenchPruv -v -count=1 -timeout 6h

# Rescore a benchmark results file (default: the baseline) with the current
# keys and matching rules, offline and free: make bench-rescore RESULTS=<file>
bench-rescore:
	@f='$(or $(RESULTS),bench/baseline.json)'; \
	case "$$f" in /*) ;; *) f="$(CURDIR)/$$f" ;; esac; \
	if [ ! -f "$$f" ]; then echo "bench-rescore: $$f not found; pass RESULTS=<results file>, or record a baseline first (docs/benchmark.md)" >&2; exit 1; fi; \
	SIFT_BENCH_RESCORE="$$f" go test ./internal/bench -run TestBenchRescore -v -count=1

# Regenerate schemas/*.json from the Go contract types.
schemas:
	UPDATE_SCHEMAS=1 go test ./internal/schema -run TestPublishedSchemasUpToDate -count=1

lint:
	gofmt -l . | (! grep .)
	go vet ./...

clean:
	rm -rf bin
