.PHONY: check check-docs check-tool setup

check: check-docs check-tool ## Everything. Same command locally and in the Git hooks

check-docs: ## Links, private data, and logo files
	python3 tools/check.py

check-tool: ## Quota tool: gofmt, vet, and tests
	$(MAKE) --no-print-directory -C tools/t3-quota-mcp vet test

setup: ## Turn on the Git hooks
	git config core.hooksPath .githooks
