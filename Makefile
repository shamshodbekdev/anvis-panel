VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO_IMAGE := mirror.gcr.io/library/golang:1.27

.PHONY: install-it container-it firewall-it runtime-it release cutover-it update-it shadow e2e agent-dns-it ui-it qr-it ci-local agent-files-it agent-pg-it agent-cron-it agent-render-check agent-web-it agent-mail-it test build run fmt docker-test clean

test:
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }
	go vet ./...
	go test -race -count=1 ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o .bin/anvisd ./cmd/anvisd
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o .bin/anvisctl ./cmd/anvisctl

run: build
	ANVIS_LISTEN=127.0.0.1:1600 ANVIS_LOG_LEVEL=debug ./.bin/anvisd

fmt:
	gofmt -w .

docker-test:
	docker run --rm -v "$(CURDIR)":/src -w /src -e GOCACHE=/tmp/gocache $(GO_IMAGE) \
		sh -c 'test -z "$$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./...'

clean:
	rm -rf .bin dist

# ---- anvis-agent (Rust) ---------------------------------------------------------------
RUST_IMAGE ?= rust:1-bookworm
AGENT_BIN = agent/target/x86_64-unknown-linux-musl/release/anvis-agent

agent-test: ## fmt check, clippy and unit tests of the Rust agent
	docker run --rm -v $(CURDIR)/agent:/src -w /src $(RUST_IMAGE) sh -c \
	  'rustup component add rustfmt clippy >/dev/null 2>&1; cargo fmt --check && cargo clippy --all-targets -- -D warnings && cargo test'

agent-build: ## static (musl) release binary of the agent
	docker run --rm -v $(CURDIR)/agent:/src -w /src $(RUST_IMAGE) sh -c \
	  'rustup target add x86_64-unknown-linux-musl >/dev/null 2>&1; apt-get update -qq && apt-get install -y -qq musl-tools >/dev/null; cargo build --release --target x86_64-unknown-linux-musl'

agent-render-check: agent-build ## render every kind of site and check it with real nginx -t / httpd -t
	docker run --rm -v $(CURDIR)/$(AGENT_BIN):/usr/sbin/anvis-agent:ro \
	  -v $(CURDIR)/agent/tests/render_check.py:/rc.py:ro rockylinux:9 sh -c '\
	  dnf -q -y install python3 nginx httpd openssl >/dev/null 2>&1 && python3 /rc.py'

agent-web-it: agent-build ## web operations with real nginx + Apache, as root, in a Rocky Linux 9 container
	docker run --rm -v $(CURDIR)/$(AGENT_BIN):/usr/sbin/anvis-agent:ro \
	  -v $(CURDIR)/agent/tests/web_it.py:/wit.py:ro rockylinux:9 sh -c '\
	  dnf -q -y install python3 nginx httpd openssl procps-ng util-linux logrotate >/dev/null 2>&1 && python3 /wit.py'

agent-mail-it: agent-build ## mail, FTP and MySQL operations with real exim, Dovecot, proftpd and MySQL 8, as root, in a Rocky Linux 9 container
	docker run --rm -v $(CURDIR)/$(AGENT_BIN):/usr/sbin/anvis-agent:ro \
	  -v $(CURDIR)/agent/tests/mail_it.py:/mit.py:ro -v $(CURDIR)/deploy/cutover/anvis-cutover:/anvis-cutover:ro rockylinux:9 sh -c '\
	  dnf -q -y install epel-release dnf-plugins-core >/dev/null 2>&1 && dnf config-manager --set-enabled crb && dnf -q -y install --allowerasing python3 procps-ng util-linux openssl curl \
	    mysql-server dovecot exim proftpd libcap >/dev/null 2>&1 && setcap -r /usr/libexec/mysqld && python3 /mit.py'

agent-dns-it: agent-build ## DNS zones with the real PowerDNS (gmysql) and MySQL 8, answers checked with dig, as root, in a Rocky Linux 9 container
	docker run --rm -v $(CURDIR)/$(AGENT_BIN):/usr/sbin/anvis-agent:ro \
	  -v $(CURDIR)/agent/tests/dns_it.py:/dit.py:ro mirror.gcr.io/library/rockylinux:9 sh -c '\
	  dnf -q -y install epel-release >/dev/null 2>&1 && dnf -q -y install python3 procps-ng mysql-server pdns bind-utils libcap >/dev/null 2>&1 && \
	  dnf -q -y --setopt=tsflags= install pdns-backend-mysql >/dev/null 2>&1 && setcap -r /usr/libexec/mysqld && python3 /dit.py'

agent-cron-it: agent-build ## cron jobs with the real cronie (crontab -T, crond), as root, in a Rocky Linux 9 container
	docker run --rm -v $(CURDIR)/$(AGENT_BIN):/usr/sbin/anvis-agent:ro \
	  -v $(CURDIR)/agent/tests/cron_it.py:/cit.py:ro rockylinux:9 sh -c '\
	  dnf -q -y install python3 cronie procps-ng util-linux >/dev/null 2>&1 && python3 /cit.py'

agent-pg-it: agent-build ## PostgreSQL databases and roles against a real PostgreSQL, as root, in a Rocky Linux 9 container
	docker run --rm -v $(CURDIR)/$(AGENT_BIN):/usr/sbin/anvis-agent:ro \
	  -v $(CURDIR)/agent/tests/pg_it.py:/pit.py:ro rockylinux:9 sh -c '\
	  dnf -q -y install python3 postgresql-server postgresql procps-ng util-linux >/dev/null 2>&1 && python3 /pit.py'

agent-files-it: agent-build ## file manager jobs run as the account (UID drop, links, archives), as root, in a Rocky Linux 9 container
	docker run --rm -v $(CURDIR)/$(AGENT_BIN):/usr/sbin/anvis-agent:ro \
	  -v $(CURDIR)/agent/tests/files_it.py:/fit.py:ro rockylinux:9 sh -c '\
	  dnf -q -y install python3 zip unzip tar procps-ng util-linux >/dev/null 2>&1 && python3 /fit.py'

agent-it: agent-build ## integration test: the agent as root in a disposable Rocky Linux 9 container
	docker run --rm -v $(CURDIR)/$(AGENT_BIN):/usr/sbin/anvis-agent:ro \
	  -v $(CURDIR)/agent/tests/integration.py:/it.py:ro rockylinux:9 sh -c '\
	  dnf -q -y install python3 procps-ng util-linux >/dev/null 2>&1; groupadd -r anvisweb; useradd -r apache; \
	  mkdir -p /run/anvis /var/www; (/usr/sbin/anvis-agent --max-in-flight 64 2>/tmp/agent.log &); sleep 0.5; python3 /it.py'

ci-local: ## every CI step, locally; run before each push
	deploy/tools/ci-local.sh

container-it: agent-build ## accounts' containers on a real Docker: isolation and limits
	AGENT_BIN=$(CURDIR)/$(AGENT_BIN) agent/tests/container-it.sh

firewall-it: ## the containers' firewall in a privileged throw-away container (its own network namespace)
	deploy/firewall/firewall-it.sh

runtime-it: ## the image every account's container runs: every language as the account, with its limits
	deploy/runtime/runtime-it.sh

ui-it: agent-build ## the panel's pages in Chromium (Playwright) against a disposable node
	docker run --rm -v $(CURDIR):/src -w /src -e CGO_ENABLED=0 mirror.gcr.io/library/golang:1.27 go build -trimpath -o .bin/anvisd ./cmd/anvisd
	deploy/e2e/ui-it.sh

qr-it: ## the QR codes of two-factor sign-in scan: zbar reads a symbol of every version
	deploy/tools/qr-it.sh

acme-it: ## ACME client against Pebble (Let's Encrypt's test CA), real HTTP-01 validation
	deploy/tools/acme-it.sh

release: agent-build ## a release in dist/ (VERSION=X.Y.Z; signed when ANVIS_RELEASE_KEY is set)
	docker run --rm -v $(CURDIR):/src -w /src -e ANVIS_RELEASE_KEY -e GOFLAGS=-buildvcs=false $(GO_IMAGE) \
	  deploy/tools/release.sh $(VERSION) dist agent/target/x86_64-unknown-linux-musl/release/anvis-agent

install-it: agent-build ## deploy/install.sh on a fresh Rocky Linux 9 container, with a release signed by a throw-away key
	deploy/tools/install-it.sh

cutover-it: agent-build ## anvis-cutover: install, rehearse, switch and rollback on a stand-in of a server with the previous panel
	deploy/cutover/cutover-it.sh

update-it: agent-build ## anvisctl update, backup and restore on a real installation (signed test releases)
	deploy/tools/update-it.sh

shadow: agent-build ## shadow run: the hosting service and the mobile panel against a disposable node
	docker run --rm -v $(CURDIR):/src -w /src -e CGO_ENABLED=0 mirror.gcr.io/library/golang:1.27 go build -trimpath -o .bin/anvisd ./cmd/anvisd
	deploy/shadow/shadow-it.sh

e2e: shadow ## (the end-to-end run of the platform's clients is the shadow run)
