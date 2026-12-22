//! MySQL databases and users of an account, through the server's own client with the
//! administrator's option file. Every name must carry the account's prefix
//! (`<account>_…`), so no operation reaches another account's data or a system schema.
//! Only `mysql_native_password` hashes reach the agent, never passwords.
//! The one exception are users the previous panel made without the prefix: such a
//! "legacy" user counts as the account's while every privilege it has is on the
//! account's databases (and it has no global one); it can be changed, suspended and
//! dropped, never created.
//! phpMyAdmin is opened with a short-lived "session user", `<account>_S` and twelve
//! upper-case hex digits (the expiry, Unix seconds, then four random ones): upper case
//! no customer name can have. It holds one database, is gone when it expires, when its
//! account is suspended or released, and when its database is dropped.
//! Layout as the previous panel left it (docs/ISPMGR-COMPAT.md): users at 'localhost',
//! renamed to 'dsbl_localhost' while their account is suspended.

use crate::ops::Ops;
use crate::proto::{Code, OpError, OpResult, invalid};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;

#[derive(Clone, Debug)]
pub struct DbConfig {
    pub mysql: String,
    /// Option file with the administrator's credentials (never read by the agent itself).
    pub defaults_file: String,
    /// MySQL Governor's control tool, when the node has it.
    pub dbctl: String,
}

impl Default for DbConfig {
    fn default() -> Self {
        DbConfig {
            mysql: "/usr/bin/mysql".into(),
            defaults_file: "/root/.my.cnf".into(),
            dbctl: "/usr/sbin/dbctl".into(),
        }
    }
}

pub const ACTIVE_HOST: &str = "localhost";
pub const SUSPENDED_HOST: &str = "dsbl_localhost";
const CHARSETS: &[&str] = &[
    "utf8mb4", "utf8mb3", "utf8", "latin1", "cp1251", "koi8r", "ascii",
];

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct CreateArgs {
    pub account: String,
    pub name: String,
    #[serde(default = "utf8mb4")]
    pub charset: String,
}

fn utf8mb4() -> String {
    "utf8mb4".into()
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct NameArgs {
    pub account: String,
    pub name: String,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct UserArgs {
    pub account: String,
    pub name: String,
    /// "*<40 hex>" (mysql_native_password); required for a new user, else optional.
    #[serde(default)]
    pub hash: Option<String>,
    /// Databases the user gets every privilege on.
    #[serde(default)]
    pub grant: Vec<String>,
    /// The plan's limits; given, they are set with the user (else the user's stay).
    #[serde(default)]
    pub limits: Option<Limits>,
}

/// MySQL's own per-user resource limits (0: none), from the account's plan.
#[derive(Deserialize, Default, Clone, Copy, Debug, PartialEq)]
#[serde(deny_unknown_fields)]
pub struct Limits {
    #[serde(default)]
    pub max_user_connections: u32,
    #[serde(default)]
    pub max_queries_per_hour: u32,
    #[serde(default)]
    pub max_updates_per_hour: u32,
    #[serde(default)]
    pub max_connections_per_hour: u32,
}

impl Limits {
    fn check(&self) -> Result<(), OpError> {
        if self.max_user_connections > 10_000
            || [
                self.max_queries_per_hour,
                self.max_updates_per_hour,
                self.max_connections_per_hour,
            ]
            .iter()
            .any(|n| *n > 100_000_000)
        {
            return Err(invalid("limits: out of range"));
        }
        Ok(())
    }

    /// The `WITH …` clause of CREATE/ALTER USER (all four, so a lifted limit goes back to 0).
    fn clause(&self) -> String {
        format!(
            "WITH MAX_USER_CONNECTIONS {} MAX_QUERIES_PER_HOUR {} MAX_UPDATES_PER_HOUR {} MAX_CONNECTIONS_PER_HOUR {}",
            self.max_user_connections,
            self.max_queries_per_hour,
            self.max_updates_per_hour,
            self.max_connections_per_hour
        )
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct LimitsArgs {
    pub account: String,
    pub limits: Limits,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct WatchdogArgs {
    /// Statements of hosting accounts running longer than this are stopped (KILL QUERY).
    pub max_seconds: u32,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct AccountArgs {
    pub account: String,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SessionArgs {
    pub account: String,
    /// `<account>_S` + 12 upper-case hex: the expiry (8) and 4 random digits.
    pub name: String,
    /// "*<40 hex>" of the one-time password the panel made.
    pub hash: String,
    pub db: String,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SweepArgs {
    /// Drop session users that expired before this (Unix seconds).
    pub before: u64,
    /// Instead: every session user of this account, expired or not.
    #[serde(default)]
    pub account: Option<String>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SuspendArgs {
    pub account: String,
    pub suspended: bool,
}

/// `<account>_` followed by lower-case letters, digits and '_', at most `max` in all.
pub fn valid_db_name(account: &str, name: &str, max: usize) -> bool {
    name.len() <= max
        && name
            .strip_prefix(account)
            .and_then(|r| r.strip_prefix('_'))
            .is_some_and(|r| {
                !r.is_empty()
                    && r.bytes()
                        .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'_')
            })
}

fn valid_native_hash(h: &str) -> bool {
    h.len() == 41
        && h.starts_with('*')
        && h[1..]
            .bytes()
            .all(|c| c.is_ascii_digit() || (b'A'..=b'F').contains(&c))
}

/// The expiry of a session user of the account, if `name` is one.
pub fn session_expiry(account: &str, name: &str) -> Option<u64> {
    let rest = name.strip_prefix(account)?.strip_prefix("_S")?;
    if name.len() > 32
        || rest.len() != 12
        || !rest
            .bytes()
            .all(|c| c.is_ascii_digit() || (b'A'..=b'F').contains(&c))
    {
        return None;
    }
    u64::from_str_radix(&rest[..8], 16).ok()
}

/// Any account's session user: (account, expiry).
fn any_session(name: &str) -> Option<(&str, u64)> {
    let cut = name.rfind("_S")?;
    let account = &name[..cut];
    if account.is_empty() {
        return None;
    }
    session_expiry(account, name).map(|e| (account, e))
}

/// A plain user name the previous panel may have made without the account's prefix.
fn valid_legacy_name(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= 32
        && name
            .bytes()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'_')
}

/// A database name in a GRANT is a pattern: '_' and '%' are escaped to mean themselves.
fn grant_pattern(db: &str) -> String {
    db.replace('_', "\\_").replace('%', "\\%")
}

impl<S: Sys> Ops<S> {
    /// Runs SQL (statements on stdin, never in argv) and returns the rows, tab-separated.
    pub(crate) fn sql(&self, statements: &str) -> Result<Vec<Vec<String>>, OpError> {
        let c = &self.cfg.db;
        let defaults = format!("--defaults-file={}", c.defaults_file);
        let out = self.sys.run(
            &[
                &c.mysql,
                &defaults,
                "--batch",
                "--skip-column-names",
                "--raw",
            ],
            Some(statements.as_bytes()),
        )?;
        Ok(out
            .lines()
            .filter(|l| !l.is_empty())
            .map(|l| l.split('\t').map(str::to_owned).collect())
            .collect())
    }

    fn check_db(&self, account: &str, name: &str, max: usize) -> Result<(), OpError> {
        self.must(account)?;
        if !valid_db_name(account, name, max) {
            return Err(invalid(format!(
                "{name:?}: a name {account}_… of lower-case letters, digits and _, at most {max}"
            )));
        }
        Ok(())
    }

    /// The account's legacy users (name, host): no prefix, every database privilege on
    /// the account's databases, no global privilege.
    fn legacy_users(&self, account: &str) -> Result<Vec<(String, String)>, OpError> {
        let rows = self.sql(&format!(
            "SELECT d.user, d.host, d.db, \
             IF(u.select_priv = 'N' AND u.insert_priv = 'N' AND u.update_priv = 'N' AND u.delete_priv = 'N' \
             AND u.create_priv = 'N' AND u.drop_priv = 'N' AND u.super_priv = 'N' AND u.grant_priv = 'N' \
             AND u.create_user_priv = 'N' AND u.file_priv = 'N', 'local', 'global') \
             FROM mysql.db d JOIN mysql.user u ON u.user = d.user AND u.host = d.host \
             WHERE d.host IN ('{ACTIVE_HOST}', '{SUSPENDED_HOST}') AND d.user NOT LIKE '{}\\_%';",
            account.replace('_', "\\_")
        ))?;
        // per user and host: does every row belong to the account?
        let mut seen: std::collections::BTreeMap<(String, String), bool> = Default::default();
        for r in rows {
            if r.len() != 4 {
                continue;
            }
            let db = r[2].replace("\\_", "_");
            let ours = valid_legacy_name(&r[0])
                && !valid_db_name(account, &r[0], 32)
                && valid_db_name(account, &db, 64)
                && r[3] == "local";
            let e = seen.entry((r[0].clone(), r[1].clone())).or_insert(true);
            *e = *e && ours;
        }
        // a name is the account's only if it is at no host held by another
        let mut out: Vec<(String, String)> = Vec::new();
        for ((user, host), ours) in &seen {
            let all = seen.iter().filter(|((u, _), _)| u == user).all(|(_, o)| *o);
            if *ours && all {
                out.push((user.clone(), host.clone()));
            }
        }
        Ok(out)
    }

    fn is_legacy(&self, account: &str, name: &str) -> Result<bool, OpError> {
        Ok(self.legacy_users(account)?.iter().any(|(u, _)| u == name))
    }

    /// A user name the operation may touch: prefixed, or one of the account's legacy users.
    fn check_user(&self, account: &str, name: &str) -> Result<(), OpError> {
        self.must(account)?;
        if valid_db_name(account, name, 32) || self.is_legacy(account, name)? {
            return Ok(());
        }
        self.check_db(account, name, 32)
    }

    /// The host a user of the account is at ('localhost' or, suspended, 'dsbl_localhost').
    fn user_host(&self, user: &str) -> Result<Option<String>, OpError> {
        let rows = self.sql(&format!(
            "SELECT host FROM mysql.user WHERE user = '{user}' AND host IN ('{ACTIVE_HOST}', '{SUSPENDED_HOST}');"
        ))?;
        Ok(rows.into_iter().next().map(|r| r[0].clone()))
    }

    pub(crate) fn db_create(&self, a: CreateArgs) -> OpResult {
        self.check_db(&a.account, &a.name, 64)?;
        if !CHARSETS.contains(&a.charset.as_str()) {
            return Err(invalid(format!("charset {:?} is not offered", a.charset)));
        }
        if !self
            .sql(&format!(
                "SHOW DATABASES LIKE '{}';",
                grant_pattern(&a.name)
            ))?
            .is_empty()
        {
            return Err(OpError::new(
                Code::Exists,
                format!("database {} exists", a.name),
            ));
        }
        self.sql(&format!(
            "CREATE DATABASE `{}` CHARACTER SET {};",
            a.name, a.charset
        ))?;
        Ok(json!({}))
    }

    /// Drops the database and takes back the privileges given on it, so a database made
    /// later under the same name does not open to its old users.
    pub(crate) fn db_drop(&self, a: NameArgs) -> OpResult {
        self.check_db(&a.account, &a.name, 64)?;
        let pattern = grant_pattern(&a.name);
        let holders = self.sql(&format!(
            "SELECT user, host FROM mysql.db WHERE db = '{}';",
            pattern.replace('\\', "\\\\")
        ))?;
        let legacy = self.legacy_users(&a.account)?;
        let mut sql = format!("DROP DATABASE IF EXISTS `{}`;\n", a.name);
        for h in holders {
            if h.len() != 2 {
                continue;
            }
            // a legacy user cannot be told apart once it has no database left: it goes
            // with its last one (as the panel drops a user left without databases)
            if legacy.contains(&(h[0].clone(), h[1].clone())) {
                let others = self.sql(&format!(
                    "SELECT COUNT(*) FROM mysql.db WHERE user = '{}' AND db <> '{}';",
                    h[0],
                    pattern.replace('\\', "\\\\")
                ))?;
                if others
                    .first()
                    .and_then(|r| r.first())
                    .is_some_and(|n| n == "0")
                {
                    sql += &format!("DROP USER IF EXISTS '{}'@'{}';\n", h[0], h[1]);
                    continue;
                }
            }
            // a phpMyAdmin session on the database ends with it
            if session_expiry(&a.account, &h[0]).is_some() {
                sql += &format!("DROP USER IF EXISTS '{}'@'{}';\n", h[0], h[1]);
                continue;
            }
            // only the account's users; anything else is left to the administrator
            if (valid_db_name(&a.account, &h[0], 32)
                || legacy.contains(&(h[0].clone(), h[1].clone())))
                && [ACTIVE_HOST, SUSPENDED_HOST].contains(&h[1].as_str())
            {
                for what in ["ALL PRIVILEGES", "GRANT OPTION"] {
                    sql += &format!(
                        "REVOKE {what} ON `{pattern}`.* FROM '{}'@'{}';\n",
                        h[0], h[1]
                    );
                }
            }
        }
        self.sql(&sql)?;
        Ok(json!({}))
    }

    /// Creates the user or changes its password, and grants it the given databases.
    pub(crate) fn db_user_set(&self, a: UserArgs) -> OpResult {
        self.check_user(&a.account, &a.name)?;
        if let Some(h) = &a.hash
            && !valid_native_hash(h)
        {
            return Err(invalid("hash: *<40 hex> (mysql_native_password)"));
        }
        for db in &a.grant {
            self.check_db(&a.account, db, 64)?;
        }
        if let Some(l) = &a.limits {
            l.check()?;
        }
        let mut sql = String::new();
        let host = match self.user_host(&a.name)? {
            Some(host) => {
                if let Some(h) = &a.hash {
                    sql += &format!(
                        "ALTER USER '{}'@'{host}' IDENTIFIED WITH mysql_native_password AS '{h}';\n",
                        a.name
                    );
                }
                host
            }
            None => {
                let h = a
                    .hash
                    .as_ref()
                    .ok_or_else(|| invalid("hash: required for a new user"))?;
                sql += &format!(
                    "CREATE USER '{}'@'{ACTIVE_HOST}' IDENTIFIED WITH mysql_native_password AS '{h}';\n",
                    a.name
                );
                ACTIVE_HOST.to_string()
            }
        };
        if let Some(l) = &a.limits {
            sql += &format!("ALTER USER '{}'@'{host}' {};\n", a.name, l.clause());
        }
        for db in &a.grant {
            sql += &format!(
                "GRANT ALL PRIVILEGES ON `{}`.* TO '{}'@'{host}' WITH GRANT OPTION;\n",
                grant_pattern(db),
                a.name
            );
        }
        if !sql.is_empty() {
            self.sql(&sql)?;
        }
        Ok(json!({"host": host}))
    }

    /// The plan's limits on every database user of the account (its legacy users too).
    pub(crate) fn db_limits(&self, a: LimitsArgs) -> OpResult {
        self.must(&a.account)?;
        a.limits.check()?;
        let mut users = self.account_db_users(&a.account)?;
        users.extend(self.legacy_users(&a.account)?);
        let sql: String = users
            .iter()
            .map(|(u, h)| format!("ALTER USER '{u}'@'{h}' {};\n", a.limits.clause()))
            .collect();
        if !sql.is_empty() {
            self.sql(&sql)?;
        }
        Ok(json!({"users": users.len()}))
    }

    /// Stops statements of hosting accounts' users that run longer than max_seconds; the
    /// server's own users and anyone not an account's are never touched.
    pub(crate) fn db_watchdog(&self, a: WatchdogArgs) -> OpResult {
        if !(10..=86_400).contains(&a.max_seconds) {
            return Err(invalid("max_seconds: 10-86400"));
        }
        let rows = self.sql(&format!(
            "SELECT id, user, time FROM information_schema.processlist WHERE command = 'Query' AND time >= {} ORDER BY id;",
            a.max_seconds
        ))?;
        let mut stopped = Vec::new();
        for r in rows {
            if r.len() != 3 {
                continue;
            }
            let (Ok(id), Ok(secs)) = (r[0].parse::<u64>(), r[2].parse::<u64>()) else {
                continue;
            };
            let Some(account) = self.db_user_account(&r[1]) else {
                continue;
            };
            // one by one: a statement that finished meanwhile fails alone, the rest still go
            if self.sql(&format!("KILL QUERY {id};")).is_ok() {
                stopped.push(json!({"account": account, "user": r[1], "seconds": secs}));
            }
        }
        Ok(json!({"stopped": stopped}))
    }

    /// The hosting account a prefixed user name belongs to (`<account>_…`, session users too).
    fn db_user_account(&self, user: &str) -> Option<String> {
        user.match_indices('_')
            .find_map(|(i, _)| {
                let account = &user[..i];
                (!account.is_empty()
                    && valid_db_name(account, user, 32)
                    && self.managed(account).ok().flatten().is_some())
                .then(|| account.to_string())
            })
            .or_else(|| {
                // session users: <account>_S + 12 upper-case hex
                any_session(user)
                    .filter(|(acc, _)| self.managed(acc).ok().flatten().is_some())
                    .map(|(acc, _)| acc.to_string())
            })
    }

    pub(crate) fn db_user_drop(&self, a: NameArgs) -> OpResult {
        self.must(&a.account)?;
        if !valid_db_name(&a.account, &a.name, 32)
            && valid_legacy_name(&a.name)
            && self.user_host(&a.name)?.is_none()
        {
            // a legacy user goes with its last database: the caller learns it is gone
            return Err(OpError::new(
                Code::NotFound,
                format!("no database user {}", a.name),
            ));
        }
        self.check_user(&a.account, &a.name)?;
        self.sql(&format!(
            "DROP USER IF EXISTS '{0}'@'{ACTIVE_HOST}', '{0}'@'{SUSPENDED_HOST}';",
            a.name
        ))?;
        Ok(json!({}))
    }

    /// The account's database users (name, host).
    fn account_db_users(&self, account: &str) -> Result<Vec<(String, String)>, OpError> {
        let rows = self.sql(&format!(
            "SELECT user, host FROM mysql.user WHERE user LIKE '{}\\_%' AND host IN ('{ACTIVE_HOST}', '{SUSPENDED_HOST}');",
            account.replace('_', "\\_")
        ))?;
        let mut users: Vec<(String, String)> = rows
            .into_iter()
            .filter(|r| r.len() == 2 && valid_db_name(account, &r[0], 32))
            .map(|r| (r[0].clone(), r[1].clone()))
            .collect();
        users.extend(self.legacy_users(account)?);
        Ok(users)
    }

    /// Suspending moves every user of the account to 'dsbl_localhost' (no sign-in is
    /// possible from there) and ends its connections; resuming moves them back.
    pub(crate) fn db_suspend(&self, a: SuspendArgs) -> OpResult {
        self.must(&a.account)?;
        if a.suspended {
            self.drop_sessions(Some(&a.account), 0)?;
        }
        let (from, to) = if a.suspended {
            (ACTIVE_HOST, SUSPENDED_HOST)
        } else {
            (SUSPENDED_HOST, ACTIVE_HOST)
        };
        let users: Vec<String> = self
            .account_db_users(&a.account)?
            .into_iter()
            .filter(|(_, h)| h == from)
            .map(|(u, _)| u)
            .collect();
        if !users.is_empty() {
            let renames: Vec<String> = users
                .iter()
                .map(|u| format!("'{u}'@'{from}' TO '{u}'@'{to}'"))
                .collect();
            self.sql(&format!("RENAME USER {};", renames.join(", ")))?;
        }
        let killed = if a.suspended {
            self.kill_connections(&a.account)?
        } else {
            0
        };
        Ok(json!({"users": users, "killed": killed}))
    }

    fn kill_connections(&self, account: &str) -> Result<usize, OpError> {
        let legacy: Vec<String> = self
            .legacy_users(account)?
            .into_iter()
            .map(|(u, _)| u)
            .collect();
        let mut names = vec![format!("user LIKE '{}\\_%'", account.replace('_', "\\_"))];
        names.extend(legacy.iter().map(|u| format!("user = '{u}'")));
        let rows = self.sql(&format!(
            "SELECT id, user FROM information_schema.processlist WHERE {};",
            names.join(" OR ")
        ))?;
        let mut killed = 0;
        for r in rows {
            if r.len() == 2
                && (valid_db_name(account, &r[1], 32)
                    || legacy.contains(&r[1])
                    || session_expiry(account, &r[1]).is_some())
                && r[0].bytes().all(|c| c.is_ascii_digit())
                // a connection that ended meanwhile is not an error
                && self.sql(&format!("KILL CONNECTION {};", r[0])).is_ok()
            {
                killed += 1;
            }
        }
        Ok(killed)
    }

    /// Before an account is deleted: lift MySQL Governor's hold on it (if the node has
    /// Governor) and end its connections, so deleting it does not wait on its queries.
    pub(crate) fn db_release(&self, a: AccountArgs) -> OpResult {
        self.must(&a.account)?;
        let governor = std::path::Path::new(&self.cfg.db.dbctl).exists();
        if governor {
            let _ = self
                .sys
                .run(&[&self.cfg.db.dbctl, "unrestrict", &a.account], None);
        }
        let users: Vec<String> = self
            .account_db_users(&a.account)?
            .into_iter()
            .map(|(u, _)| u)
            .collect();
        self.drop_sessions(Some(&a.account), 0)?;
        let killed = self.kill_connections(&a.account)?;
        Ok(json!({"mysql_users": users, "killed": killed, "governor": governor}))
    }

    /// Size in bytes of each of the account's databases.
    pub(crate) fn db_sizes(&self, a: AccountArgs) -> OpResult {
        self.must(&a.account)?;
        let rows = self.sql(&format!(
            "SELECT table_schema, COALESCE(SUM(data_length + index_length), 0) FROM information_schema.tables \
             WHERE table_schema LIKE '{}\\_%' GROUP BY table_schema;",
            a.account.replace('_', "\\_")
        ))?;
        let mut out = serde_json::Map::new();
        for r in rows {
            if r.len() == 2
                && valid_db_name(&a.account, &r[0], 64)
                && let Ok(n) = r[1].parse::<u64>()
            {
                out.insert(r[0].clone(), json!(n));
            }
        }
        Ok(serde_json::Value::Object(out))
    }

    /// The MySQL server's version as the server reports it ("8.0.46-cll-lve").
    pub(crate) fn db_version(&self) -> OpResult {
        let rows = self.sql("SELECT VERSION();")?;
        let v = rows
            .first()
            .and_then(|r| r.first())
            .cloned()
            .unwrap_or_default();
        if v.is_empty()
            || !v
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || ".-_+~".contains(c))
        {
            return Err(invalid(format!("unexpected server version {v:?}")));
        }
        Ok(json!({ "version": v }))
    }

    /// A phpMyAdmin session user on one database of the account.
    pub(crate) fn db_session_open(&self, a: SessionArgs) -> OpResult {
        self.check_db(&a.account, &a.db, 64)?;
        if session_expiry(&a.account, &a.name).is_none() {
            return Err(invalid(format!(
                "{:?}: {}_S and 12 upper-case hex digits",
                a.name, a.account
            )));
        }
        if !valid_native_hash(&a.hash) {
            return Err(invalid("hash: *<40 hex> (mysql_native_password)"));
        }
        if self
            .sql(&format!("SHOW DATABASES LIKE '{}';", grant_pattern(&a.db)))?
            .is_empty()
        {
            return Err(OpError::new(
                Code::NotFound,
                format!("no database {}", a.db),
            ));
        }
        self.sql(&format!(
            "CREATE USER '{0}'@'{ACTIVE_HOST}' IDENTIFIED WITH mysql_native_password AS '{1}';\n\
             GRANT ALL PRIVILEGES ON `{2}`.* TO '{0}'@'{ACTIVE_HOST}';",
            a.name,
            a.hash,
            grant_pattern(&a.db)
        ))?;
        Ok(json!({"user": a.name}))
    }

    /// Drops expired session users (or all of one account's) and ends their connections.
    pub(crate) fn db_session_sweep(&self, a: SweepArgs) -> OpResult {
        if let Some(acc) = &a.account {
            self.must(acc)?;
        }
        let dropped = self.drop_sessions(a.account.as_deref(), a.before)?;
        Ok(json!({"dropped": dropped}))
    }

    /// With an account: all its session users; without: every one expired before `before`.
    fn drop_sessions(&self, account: Option<&str>, before: u64) -> Result<Vec<String>, OpError> {
        let like = match account {
            Some(acc) => format!("{}\\_S%", acc.replace('_', "\\_")),
            None => "%\\_S%".to_string(),
        };
        let rows = self.sql(&format!(
            "SELECT user, host FROM mysql.user WHERE BINARY user LIKE BINARY '{like}' AND host IN ('{ACTIVE_HOST}', '{SUSPENDED_HOST}');"
        ))?;
        let mut names: Vec<String> = Vec::new();
        let mut sql = String::new();
        for r in rows {
            if r.len() != 2 {
                continue;
            }
            let gone = match account {
                Some(acc) => session_expiry(acc, &r[0]).is_some(),
                None => any_session(&r[0]).is_some_and(|(_, exp)| exp < before),
            };
            if gone {
                sql += &format!("DROP USER IF EXISTS '{}'@'{}';\n", r[0], r[1]);
                names.push(r[0].clone());
            }
        }
        if sql.is_empty() {
            return Ok(names);
        }
        // their connections first: a dropped user's open connection would stay
        let ids = self.sql(&format!(
            "SELECT id, user FROM information_schema.processlist WHERE user IN ({});",
            names
                .iter()
                .map(|n| format!("'{n}'"))
                .collect::<Vec<_>>()
                .join(", ")
        ))?;
        for r in ids {
            if r.len() == 2 && names.contains(&r[1]) && r[0].bytes().all(|c| c.is_ascii_digit()) {
                let _ = self.sql(&format!("KILL CONNECTION {};", r[0]));
            }
        }
        self.sql(&sql)?;
        Ok(names)
    }
}
