#!/usr/bin/env bash
# Every PHP Remi carries for EL9 (7.4 – 8.5; 8.6 is not released), each with the extensions sites use. An extension a version
# lacks is skipped (logged), the core ones never are.
set -euo pipefail
CORE="cli fpm common mysqlnd pdo gd mbstring xml opcache process"
EXTRA="intl bcmath soap pgsql pecl-zip sodium pecl-imagick-im7 pecl-imagick pecl-redis6 pecl-redis5 pecl-redis4 pecl-apcu ioncube-loader gmp ldap tidy pecl-mcrypt mcrypt pecl-memcached"
for v in 74 80 81 82 83 84 85; do
  pkgs=(); for p in $CORE; do pkgs+=("php$v-php-$p"); done
  dnf -y install --setopt=install_weak_deps=False "${pkgs[@]}"
  for p in $EXTRA; do
    dnf -y -q install --setopt=install_weak_deps=False "php$v-php-$p" >/dev/null 2>&1 || echo "php$v: no $p"
  done
  # the FPM master runs as the account: no default pool, no log under /var
  rm -f /etc/opt/remi/php$v/php-fpm.d/www.conf
done
composer=$(mktemp -d)
curl -fsSL -o "$composer/installer" https://getcomposer.org/installer
php84 "$composer/installer" --install-dir=/usr/local/bin --filename=composer
curl -fsSL -o /usr/local/bin/wp https://raw.githubusercontent.com/wp-cli/builds/gh-pages/phar/wp-cli.phar
chmod 755 /usr/local/bin/wp
rm -rf "$composer"
