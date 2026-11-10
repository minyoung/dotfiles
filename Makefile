DOTFILES := $(CURDIR)
export PATH := /opt/homebrew/bin:/home/linuxbrew/.linuxbrew/bin:$(PATH)

all: install-mise
	mise trust "$(DOTFILES)/mise.toml"
	mise bootstrap

install-brew:
	command -v brew >/dev/null || /bin/bash -c "$$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"

install-mise: install-brew
	command -v mise >/dev/null || brew install mise

.PHONY: all install-brew install-mise
