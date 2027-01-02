.PHONY: check check-docs check-tool check-shell copy copy-try setup install-betterleaks

check: check-docs check-tool ## Everything. Same command locally and on GitHub

check-docs: ## Links, private data, logo files, and the tests of the checks
	python3 tools/test_check.py
	python3 tools/test_copy_shared.py
	python3 tools/test_quota_hooks.py
	python3 tools/test_wizard.py
	python3 tools/test_install_betterleaks.py
	python3 tools/check.py

check-tool: ## Quota tool: gofmt, vet, and tests
	$(MAKE) --no-print-directory -C tools/t3-quota-mcp vet test

check-shell: ## Shell scripts, with ShellCheck. Not part of check, because not everyone has it. GitHub runs it
	git ls-files -z --cached --others --exclude-standard -- '*.sh' '.githooks/*' | xargs -0 shellcheck --severity=warning --

# The shell reads these values from the environment, so it never runs their content as code.
# Make would expand a dollar sign itself, so it is refused.
export TO REF SKILLS
no_dollar = $(if $(findstring $$,$(value TO)$(value REF)$(value SKILLS)),$(error TO, REF and SKILLS may not contain a dollar sign))

copy: ## Copy the shared files into another project: make copy TO=<folder> [SKILLS=links|copies] [REF=<commit>]
	$(no_dollar)@python3 tools/copy_shared.py --ref="$${REF:-origin/main}" $${SKILLS:+--skills="$$SKILLS"} -- "$$TO"

copy-try: ## The same in a temporary clone, and run that project's checks there. Changes nothing
	$(no_dollar)@python3 tools/copy_shared.py --try --ref="$${REF:-HEAD}" $${SKILLS:+--skills="$$SKILLS"} -- "$$TO"

setup: ## Turn on the Git hooks
	git config core.hooksPath .githooks

install-betterleaks: ## Download the pinned Betterleaks, check its checksum, and put it in ~/.local/bin
	python3 tools/install_betterleaks.py
