-- A miniature of the old panel's database (the columns the importer reads) with made-up data.
-- Read by the importer's tests (SQLite) and by deploy/cutover/cutover-it.sh (MySQL 8).
CREATE TABLE preset (id INTEGER, name TEXT, users INTEGER, level INTEGER, backup TEXT, comment TEXT);
CREATE TABLE preset_props (preset INTEGER, name TEXT, value TEXT);
CREATE TABLE users (id INTEGER, name TEXT, active TEXT, passwd TEXT, safepasswd TEXT, level INTEGER, home TEXT,
  fullname TEXT, uid INTEGER, gid INTEGER, shell TEXT, users INTEGER, preset TEXT, create_time TEXT, comment TEXT);
CREATE TABLE userprops (users INTEGER, name TEXT, value TEXT);
CREATE TABLE webdomain (id INTEGER, name TEXT, name_idn TEXT, users INTEGER, docroot TEXT, email TEXT, php TEXT,
  php_mode TEXT, php_cgi_version TEXT, secure TEXT, ssl_cert TEXT, redirect_http TEXT, active TEXT,
  charset TEXT, dirindex TEXT, ssl_port INTEGER, autosubdomain TEXT, cgi TEXT, cgi_ext TEXT, suspend_by_admin TEXT,
  log_access TEXT, log_error TEXT, rotation_period TEXT, rotation_size INTEGER, rotation_count INTEGER, analyzer TEXT,
  hsts TEXT, ssi TEXT, srv_gzip TEXT, gzip_level INTEGER, srv_cache TEXT, expire_period INTEGER, expire_times TEXT,
  ddosshield TEXT, nginx_limitrequest INTEGER, nginx_burstrequest INTEGER, redirect_www TEXT, public_docroot TEXT,
  basedir TEXT, nginx_static_ext TEXT, semantic_url TEXT, python TEXT, nodejs TEXT);
CREATE TABLE webdomain_alias (id INTEGER, name TEXT, name_idn TEXT, webdomain INTEGER);
CREATE TABLE ipaddr (id INTEGER, name TEXT);
CREATE TABLE webdomain_ipaddr (id INTEGER, value TEXT, webdomain INTEGER, ipaddr INTEGER);
CREATE TABLE sslcert (id INTEGER, elid TEXT, name TEXT, users INTEGER, valid_after TEXT, type INTEGER, info TEXT, letsencrypt INTEGER);
CREATE TABLE letsencrypt_ssl (id INTEGER, processing TEXT, verified TEXT, failed TEXT, has_error TEXT);
CREATE TABLE emaildomain (id INTEGER, name TEXT, users INTEGER, active TEXT);
CREATE TABLE email (id INTEGER, name TEXT, domain INTEGER, password TEXT, maxsize INTEGER, used INTEGER, active TEXT, note TEXT, dontsave TEXT);
CREATE TABLE email_alias (id INTEGER, name TEXT, email INTEGER);
CREATE TABLE email_forward (id INTEGER, name TEXT, email INTEGER);
CREATE TABLE db_server (id INTEGER, name TEXT, password TEXT);
CREATE TABLE db_assign (id INTEGER, name TEXT, users INTEGER, db_server INTEGER);
CREATE TABLE db_users_password (id INTEGER, name TEXT, password TEXT, db_server INTEGER);
CREATE TABLE ftp_users (id INTEGER, name TEXT, users INTEGER, home TEXT, active TEXT, password TEXT);
CREATE TABLE domain (id INTEGER, name TEXT, users INTEGER, dtype TEXT);

INSERT INTO preset VALUES (1, 'nano', NULL, 16, NULL, ''), (2, 'reseller-s', NULL, 24, NULL, 'resellers');
INSERT INTO preset_props VALUES (1, 'limit_quota', '1024'), (1, 'limit_webdomains', '1'), (2, 'limit_quota', '10240');
INSERT INTO users VALUES
  (1, 'root', 'on', NULL, NULL, 30, '/root', '', 0, 0, '/bin/bash', NULL, NULL, '', ''),
  (2, 'uxsaaa1', 'on', NULL, '$1$secret$hash', 16, '/var/www/uxsaaa1', 'Ali', 2001, 2001, '/bin/bash', NULL, 'nano', '2026-12-01 10:00', ''),
  (3, 'uxsaaa', 'off', NULL, '$1$x$y', 16, '/var/www/uxsaaa', '', 2002, 2002, '/bin/bash', 4, 'nano', '', 'expired'),
  (4, 'res1', 'on', NULL, NULL, 24, '', '', 0, 0, '', NULL, 'reseller-s', '', '');
INSERT INTO userprops VALUES (2, 'limit_quota', '1024'), (2, 'limit_cl_cpu', '50'), (2, 'letsencrypt_logs_view', 'on');
INSERT INTO webdomain (id, name, name_idn, users, docroot, email, php, php_mode, php_cgi_version, secure, ssl_cert,
  redirect_http, active, srv_gzip, gzip_level, suspend_by_admin, python, nodejs) VALUES
  (10, 'a.uz', 'a.uz', 2, '/var/www/uxsaaa1/data/www/a.uz', 'x@a.uz', 'on', 'php_mode_lsapi', '8.2', 'on', 'a.uz_le1', 'on', 'on', 'on', 5, NULL, 'off', 'off'),
  (11, 'b.uz', 'b.uz', 3, '/var/www/uxsaaa/data/www/b.uz', '', 'off', NULL, NULL, 'off', NULL, 'off', 'off', NULL, NULL, 'on', 'on', 'off');
INSERT INTO webdomain_alias VALUES (1, 'www.a.uz', 'www.a.uz', 10), (2, 'shop.a.uz', 'shop.a.uz', 10);
INSERT INTO ipaddr VALUES (1, '203.0.113.7');
INSERT INTO webdomain_ipaddr VALUES (1, NULL, 10, 1);
INSERT INTO letsencrypt_ssl VALUES (5, 'off', 'on', 'off', 'off'), (6, 'off', 'off', 'on', 'on');
INSERT INTO sslcert VALUES
  (1, NULL, 'a.uz_le1', 2, '2027-03-01', 0, 'a.uz www.a.uz', 5),
  (2, NULL, 'b.uz_le1', 3, '2026-12-01', 1, 'b.uz', 6),
  (3, NULL, 'a.uz', 2, '2036-01-01', 1, 'a.uz', NULL);
INSERT INTO emaildomain VALUES (20, 'a.uz', 2, 'on');
INSERT INTO email VALUES (30, 'info', 20, 'ENCRYPTED-BLOB', 1024, 3, 'on', 'main', 'on');
INSERT INTO email_alias VALUES (1, 'hello', 30);
INSERT INTO email_forward VALUES (1, 'boss@example.com', 30);
INSERT INTO db_server VALUES (1, 'MySQL', 'SERVER-SECRET'), (2, 'PostgreSQL', 'X');
INSERT INTO db_assign VALUES (1, 'uxsaaa1_wp', 2, 1), (2, 'uxsaaa_shop', 3, 2);
INSERT INTO db_users_password VALUES (1, 'uxsaaa1_wp', 'ENC', 1), (2, 'uxsaaa_admin', 'ENC', 1), (3, 'stray', 'ENC', 1);
INSERT INTO ftp_users VALUES (1, 'uxsaaa1_ftp', 2, '/var/www/uxsaaa1/data', 'on', 'HASH');
INSERT INTO domain VALUES (1, 'a.uz', 2, 'master');
-- Python and Node.js sites (b.uz runs its own server on a socket; a.uz a Node.js app, and an
-- old CGI-mode Python row that stays a CGI site)
CREATE TABLE python (id INTEGER, site_id INTEGER, version TEXT, work_mode INTEGER, server_path TEXT, server_args TEXT,
  listen_type INTEGER, listen TEXT, status INTEGER);
INSERT INTO python VALUES (1, 11, '3.12', 1, 'server.py', '--workers 2', 0, 'unix:/var/www/uxsaaa/data/python/0.sock', 1),
  (2, 10, '3.11', 0, 'cgi.py', '', 0, '', 1);
CREATE TABLE nodejs (id INTEGER, site_id INTEGER, version TEXT, server_path TEXT, listen_type INTEGER, listen TEXT,
  status INTEGER, start_command_type INTEGER, start_command TEXT, custom_start_command TEXT, run_before_start TEXT,
  before_start_command_type INTEGER, before_start_command TEXT, app_env TEXT);
INSERT INTO nodejs VALUES (1, 10, '20.11.1', 'app.js', 0, 'unix:/var/www/uxsaaa1/data/nodejs/0.sock', 1, 0, 'npm start', '',
  'on', 0, 'npm run build', '{"NODE_ENV": "production", "bad key": "x", "API_URL": "https://a.uz/api"}');
