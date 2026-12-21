ifdef V
	VVAL=--verbose
endif
ifdef VERBOSE
	VVAL=--verbose
endif

ifdef FAIL_WARN
export FAIL_WARN
endif

all:
	python3 setup.py $(VVAL)

test:
	python3 setup.py $(VVAL) test

clean:
	python3 setup.py $(VVAL) clean

# A debug build
debug:
	python3 setup.py build $(VVAL) --debug

debug-event-loop:
	python3 setup.py build $(VVAL) --debug --extra-logging=event-loop

# Build with the ASAN and UBSAN sanitizers
asan:
	python3 setup.py build $(VVAL) --debug --sanitize

profile:
	python3 setup.py build $(VVAL) --profile

app:
	python3 setup.py kitty.app $(VVAL)

linux-package: FORCE
	rm -rf linux-package
	python3 setup.py linux-package

FORCE:

man:
	$(MAKE) -C docs man

html:
	$(MAKE) -C docs html

dirhtml:
	$(MAKE) -C docs dirhtml

linkcheck:
	$(MAKE) -C docs linkcheck

website:
	./publish.py --only website

docs: man html


develop-docs:
	$(MAKE) -C docs develop-docs


prepare-for-cross-compile: clean all
	python3 setup.py $(VVAL) clean --clean-for-cross-compile

cross-compile:
	python3 setup.py linux-package --skip-code-generation
	

# Build and install Mist onto the system:
#
#   make stage           # build everything + stage an FHS tree into dist/stage
#   sudo make install    # copy that tree to $(PREFIX) (default: /usr/local)
#
# Override the location with e.g. `sudo make install PREFIX=/usr`.
# Unprivileged installs work too: `make install PREFIX=$HOME/.local`.

PREFIX ?= /usr/local
DESTDIR ?=

.PHONY: build stage install check-runtime-deps

build:
	./dev.sh build

stage:
	./dev.sh stage dist/stage

# Verify the staged app's runtime libraries (what it needs to RUN, as
# opposed to the build toolchain) before installing.
check-runtime-deps:
	@if [ ! -d dist/stage ]; then \
		echo "Error: dist/stage does not exist — run 'make stage' first."; \
		exit 1; \
	fi
	@if command -v ldd >/dev/null 2>&1; then \
		missing=$$( (ldd dist/stage/bin/mist 2>/dev/null; \
			find dist/stage -name 'fast_data_types*.so' -exec ldd {} \; 2>/dev/null) \
			| grep 'not found' | sort -u || true); \
		if [ -n "$$missing" ]; then \
			echo "Error: missing runtime libraries for the installed app:"; \
			echo "$$missing"; \
			echo "Install them with your package manager — see 'Runtime dependencies' in README.md."; \
			exit 1; \
		fi; \
		echo "Runtime library check passed."; \
	else \
		echo "ldd not found — skipping the runtime library check."; \
	fi

install: check-runtime-deps
	@if [ ! -d dist/stage ]; then \
		echo "Error: dist/stage does not exist — run 'make stage' first, then 'sudo make install'."; \
		exit 1; \
	fi
	mkdir -p "$(DESTDIR)$(PREFIX)"
	cp -a dist/stage/. "$(DESTDIR)$(PREFIX)/"
	@if [ "$$(id -u)" = 0 ]; then \
		cd dist/stage && find . -exec chown root:root "$(DESTDIR)$(PREFIX)"/{} \; ; \
	fi
	@echo "Installed Mist to $(DESTDIR)$(PREFIX) (binaries: $(DESTDIR)$(PREFIX)/bin/mist, kitten, kitty-slangc)"
