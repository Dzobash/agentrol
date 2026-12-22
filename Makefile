.PHONY: check check-docs check-tool setup

check: check-docs check-tool ## Everything. Same command locally and in the Git hooks

check-docs: ## Links, private data, logo files, and the tests of the checks
	python3 tools/test_check.py
	python3 tools/check.py

check-tool: ## Quota tool: gofmt, vet, and tests
	$(MAKE) --no-print-directory -C tools/t3-quota-mcp vet test

setup: ## Turn on the Git hooks
	git config core.hooksPath .githooks
