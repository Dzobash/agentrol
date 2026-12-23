.PHONY: check check-docs check-tool copy copy-try setup

check: check-docs check-tool ## Everything. Same command locally and in the Git hooks

check-docs: ## Links, private data, logo files, and the tests of the checks
	python3 tools/test_check.py
	python3 tools/test_copy_shared.py
	python3 tools/check.py

check-tool: ## Quota tool: gofmt, vet, and tests
	$(MAKE) --no-print-directory -C tools/t3-quota-mcp vet test

copy: ## Copy the shared files into another project: make copy TO=<folder> [SKILLS=links|copies] [REF=<commit>]
	python3 tools/copy_shared.py "$(TO)" --ref "$(or $(REF),origin/main)" $(if $(SKILLS),--skills "$(SKILLS)")

copy-try: ## The same in a temporary clone, and run that project's checks there. Changes nothing
	python3 tools/copy_shared.py "$(TO)" --ref "$(or $(REF),HEAD)" $(if $(SKILLS),--skills "$(SKILLS)") --try

setup: ## Turn on the Git hooks
	git config core.hooksPath .githooks
