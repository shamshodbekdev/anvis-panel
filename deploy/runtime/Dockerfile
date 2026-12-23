# anvis-runtime: what an account's container runs (docs/HOSTING-CONTAINERS.md). One image for
# every account; everything in it runs as the account's UID, with a read-only root.
FROM mirror.gcr.io/library/almalinux:9

# PHP 7.4 – 8.5 from Remi (FPM and CLI side by side), the system's Python 3.9 plus 3.11, 3.12,
# 3.14, Go, Ruby, Perl and the tools people expect in a shell.
COPY php.sh node.sh /tmp/build/
RUN set -eux; \
    dnf -y install epel-release dnf-plugins-core; dnf config-manager --set-enabled crb; \
    dnf -y install https://rpms.remirepo.net/enterprise/remi-release-9.rpm; \
    dnf -y module enable ruby:3.3; \
    dnf -y install --setopt=install_weak_deps=False \
      python3 python3-pip python3.11 python3.11-pip python3.12 python3.12-pip python3.14 python3.14-pip \
      golang ruby ruby-devel rubygems perl perl-DBI perl-DBD-MySQL \
      git rsync unzip zip tar xz bzip2 which file procps-ng less nano vim-minimal findutils \
      mysql postgresql redis sqlite ImageMagick openssh-clients openssh-server tini \
      gcc gcc-c++ make cmake pkgconf libffi-devel openssl-devel; \
    bash /tmp/build/php.sh; bash /tmp/build/node.sh; \
    dnf -y install ffmpeg-free || true; \
    dnf clean all; rm -rf /var/cache/dnf /tmp/build; \
    find / -xdev -perm /6000 -type f -exec chmod ug-s {} + ; \
    mkdir -p /usr/share/anvis-runtime

# the defaults outside a login shell (apps, cron): PHP 8.3, Node.js 22; anvis-use changes them
# for the account's shell. Go keeps its FIPS module packed (it would unpack into the cache).
RUN set -eux; ln -s /opt/remi/php83/root/usr/bin/php /usr/local/bin/php; \
    for b in node npm npx yarn pnpm; do ln -s /opt/node/22/bin/$b /usr/local/bin/$b; done
ENV GOFIPS140=off GOTOOLCHAIN=local

COPY anvis-use anvis-init anvis-python /usr/local/bin/
COPY profile.sh /etc/profile.d/anvis.sh
# sendmail (PHP's mail(), cron, scripts) goes to the node's mail gate
COPY anvis-sendmail /usr/sbin/sendmail
RUN chmod 755 /usr/sbin/sendmail && ln -sf /usr/sbin/sendmail /usr/lib/sendmail
RUN chmod 755 /usr/local/bin/anvis-use /usr/local/bin/anvis-init /usr/local/bin/anvis-python && /usr/local/bin/anvis-use --manifest > /usr/share/anvis-runtime/manifest.txt

ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["/usr/local/bin/anvis-init"]
