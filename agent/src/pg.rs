//! PostgreSQL databases and roles of an account (docs/HOSTING-CONTAINERS.md §6), through
//! `psql` as the server's superuser over its local socket. As with MySQL every name carries
//! the account's prefix (`<account>_…`), so nothing reaches another account or the system's
//! roles and databases, and only SCRAM-SHA-256 verifiers reach the agent, never passwords.
//!
//! Isolation: a new database is closed to PUBLIC (no CONNECT, no TEMP), and so are the server's
//! own `postgres` and `template1` (open to PUBLIC out of the box); its roles get CONNECT
//! and all privileges, the first of them owns it. A role logs in only with its password, at
//! most `conn_limit` connections; a suspended account's roles cannot log in and their sessions
//! end.

use crate::ops::Ops;
use crate::proto::{Code, OpError, OpResult, invalid};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;

#[derive(Clone, Debug)]
pub struct PgConfig {
    pub psql: String,
    /// The superuser `psql` runs as (peer authentication on the local socket).
    pub superuser: String,
    pub runuser: String,
}

impl Default for PgConfig {
    fn default() -> Self {
        PgConfig {
            psql: "/usr/bin/psql".into(),
            superuser: "postgres".into(),
            runuser: "/usr/sbin/runuser".into(),
        }
    }
}

/// PostgreSQL's identifier limit.
pub const MAX_NAME: usize = 63;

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
    /// "SCRAM-SHA-256$<iter>:<salt>$<stored key>:<server key>"; required for a new role.
    #[serde(default)]
    pub hash: Option<String>,
    /// Databases of the account the role gets (CONNECT and every privilege).
    #[serde(default)]
    pub grant: Vec<String>,
    /// Connections at once (the plan's limit), 1–1000.
    #[serde(default = "conn")]
    pub conn_limit: u32,
}

fn conn() -> u32 {
    20
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DropUserArgs {
    pub account: String,
    pub name: String,
    /// The account's databases: what the role owns there goes to the superuser first.
    #[serde(default)]
    pub databases: Vec<String>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SuspendArgs {
    pub account: String,
    pub suspended: bool,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct AccountArgs {
    pub account: String,
}

/// A SCRAM-SHA-256 verifier as PostgreSQL stores it: nothing that could leave a quoted literal.
pub fn valid_scram(h: &str) -> bool {
    let Some(rest) = h.strip_prefix("SCRAM-SHA-256$") else {
        return false;
    };
    let b64 = |s: &str| {
        !s.is_empty()
            && s.bytes()
                .all(|c| c.is_ascii_alphanumeric() || b"+/=".contains(&c))
    };
    let Some((iter_salt, keys)) = rest.split_once('$') else {
        return false;
    };
    let Some((iter, salt)) = iter_salt.split_once(':') else {
        return false;
    };
    let Some((stored, server)) = keys.split_once(':') else {
        return false;
    };
    h.len() <= 200
        && iter
            .parse::<u32>()
            .is_ok_and(|n| (4096..=1_000_000).contains(&n))
        && b64(salt)
        && b64(stored)
        && b64(server)
}

impl<S: Sys> Ops<S> {
    /// Runs SQL (on stdin, never in argv) as the superuser in database `db`; rows tab-separated.
    fn pg_sql(&self, db: &str, sql: &str) -> Result<Vec<Vec<String>>, OpError> {
        let c = &self.cfg.pg;
        let out = self.sys.run(
            &[
                &c.runuser,
                "-u",
                &c.superuser,
                "--",
                &c.psql,
                "-X",
                "-q",
                "-A",
                "-t",
                "-F",
                "\t",
                "-v",
                "ON_ERROR_STOP=1",
                "-d",
                db,
            ],
            Some(sql.as_bytes()),
        )?;
        Ok(out
            .lines()
            .filter(|l| !l.is_empty())
            .map(|l| l.split('\t').map(str::to_owned).collect())
            .collect())
    }

    fn check_pg(&self, account: &str, name: &str) -> Result<(), OpError> {
        self.must(account)?;
        if !crate::db::valid_db_name(account, name, MAX_NAME) {
            return Err(invalid(format!(
                "{name:?}: a name {account}_… of lower-case letters, digits and _, at most {MAX_NAME}"
            )));
        }
        Ok(())
    }

    fn pg_exists(&self, what: &str, name: &str) -> Result<bool, OpError> {
        // name is checked (letters, digits, _) before it gets here
        let q = match what {
            "db" => format!("SELECT 1 FROM pg_database WHERE datname = '{name}';"),
            _ => format!("SELECT 1 FROM pg_roles WHERE rolname = '{name}';"),
        };
        Ok(!self.pg_sql("postgres", &q)?.is_empty())
    }

    pub(crate) fn pg_db_create(&self, a: NameArgs) -> OpResult {
        self.check_pg(&a.account, &a.name)?;
        if self.pg_exists("db", &a.name)? {
            return Err(OpError::new(
                Code::Exists,
                format!("database {} exists", a.name),
            ));
        }
        let n = &a.name;
        // the server's own databases are closed to the accounts' roles too (PUBLIC may connect
        // to them out of the box); the superuser is not affected
        self.pg_sql(
            "postgres",
            "REVOKE CONNECT, TEMPORARY ON DATABASE postgres FROM PUBLIC;\nREVOKE CONNECT, TEMPORARY ON DATABASE template1 FROM PUBLIC;",
        )?;
        // CREATE DATABASE cannot run in a transaction block: one statement per call
        self.pg_sql(
            "postgres",
            &format!("CREATE DATABASE \"{n}\" TEMPLATE template0 ENCODING 'UTF8';"),
        )?;
        self.pg_sql(
            "postgres",
            &format!("REVOKE ALL ON DATABASE \"{n}\" FROM PUBLIC;"),
        )?;
        Ok(json!({"name": n}))
    }

    pub(crate) fn pg_db_drop(&self, a: NameArgs) -> OpResult {
        self.check_pg(&a.account, &a.name)?;
        if !self.pg_exists("db", &a.name)? {
            return Err(OpError::new(
                Code::NotFound,
                format!("no database {}", a.name),
            ));
        }
        self.pg_sql(
            "postgres",
            &format!("DROP DATABASE \"{}\" WITH (FORCE);", a.name),
        )?;
        Ok(json!({"dropped": a.name}))
    }

    pub(crate) fn pg_user_set(&self, a: UserArgs) -> OpResult {
        self.check_pg(&a.account, &a.name)?;
        if !(1..=1000).contains(&a.conn_limit) {
            return Err(invalid("conn_limit: 1-1000"));
        }
        if let Some(h) = &a.hash
            && !valid_scram(h)
        {
            return Err(invalid("hash: a SCRAM-SHA-256 verifier"));
        }
        for db in &a.grant {
            if !crate::db::valid_db_name(&a.account, db, MAX_NAME) {
                return Err(invalid(format!("grant: {db:?} is not the account's")));
            }
            if !self.pg_exists("db", db)? {
                return Err(OpError::new(Code::NotFound, format!("no database {db}")));
            }
        }
        let n = &a.name;
        let exists = self.pg_exists("role", n)?;
        let mut sql = String::from("BEGIN;\n");
        match (&a.hash, exists) {
            (None, false) => return Err(invalid("hash: a new role needs its password")),
            (Some(h), false) => {
                sql += &format!(
                    "CREATE ROLE \"{n}\" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '{h}' CONNECTION LIMIT {};\n",
                    a.conn_limit
                )
            }
            (Some(h), true) => {
                sql += &format!(
                    "ALTER ROLE \"{n}\" PASSWORD '{h}' CONNECTION LIMIT {};\n",
                    a.conn_limit
                )
            }
            (None, true) => {
                sql += &format!("ALTER ROLE \"{n}\" CONNECTION LIMIT {};\n", a.conn_limit)
            }
        }
        for db in &a.grant {
            sql += &format!("GRANT ALL ON DATABASE \"{db}\" TO \"{n}\";\n");
            // the first role of a database owns it (its schema, its objects)
            sql += &format!(
                "DO $$ BEGIN IF (SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = '{db}') = current_user \
                 THEN EXECUTE 'ALTER DATABASE \"{db}\" OWNER TO \"{n}\"'; END IF; END $$;\n"
            );
        }
        sql += "COMMIT;\n";
        self.pg_sql("postgres", &sql)?;
        // in each database: its public schema is the role's to use (PostgreSQL 15 closed it)
        for db in &a.grant {
            self.pg_sql(db, &format!("GRANT ALL ON SCHEMA public TO \"{n}\";"))?;
        }
        Ok(json!({"name": n, "created": !exists}))
    }

    pub(crate) fn pg_user_drop(&self, a: DropUserArgs) -> OpResult {
        self.check_pg(&a.account, &a.name)?;
        if !self.pg_exists("role", &a.name)? {
            return Err(OpError::new(Code::NotFound, format!("no role {}", a.name)));
        }
        let n = &a.name;
        for db in &a.databases {
            if !crate::db::valid_db_name(&a.account, db, MAX_NAME) {
                return Err(invalid(format!("databases: {db:?} is not the account's")));
            }
            if self.pg_exists("db", db)? {
                // what it owns there (tables, the database itself) stays, owned by the superuser
                self.pg_sql(
                    db,
                    &format!("REASSIGN OWNED BY \"{n}\" TO CURRENT_USER; DROP OWNED BY \"{n}\";"),
                )?;
            }
        }
        self.pg_sql(
            "postgres",
            &format!(
                "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = '{n}';\n\
                 REASSIGN OWNED BY \"{n}\" TO CURRENT_USER; DROP OWNED BY \"{n}\"; DROP ROLE \"{n}\";"
            ),
        )?;
        Ok(json!({"dropped": n}))
    }

    /// The account's roles (its prefix) cannot log in while it is suspended; their sessions end.
    pub(crate) fn pg_suspend(&self, a: SuspendArgs) -> OpResult {
        self.must(&a.account)?;
        let like = format!("{}\\_%", a.account.replace('_', "\\_"));
        let roles: Vec<String> = self
            .pg_sql(
                "postgres",
                &format!("SELECT rolname FROM pg_roles WHERE rolname LIKE '{like}' AND NOT rolsuper ORDER BY 1;"),
            )?
            .into_iter()
            .filter_map(|r| r.into_iter().next())
            .filter(|r| crate::db::valid_db_name(&a.account, r, MAX_NAME))
            .collect();
        if roles.is_empty() {
            return Ok(json!({"roles": 0}));
        }
        let mut sql = String::new();
        for r in &roles {
            sql += &format!(
                "ALTER ROLE \"{r}\" {};\n",
                if a.suspended { "NOLOGIN" } else { "LOGIN" }
            );
        }
        if a.suspended {
            let list = roles
                .iter()
                .map(|r| format!("'{r}'"))
                .collect::<Vec<_>>()
                .join(", ");
            sql += &format!(
                "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename IN ({list});\n"
            );
        }
        self.pg_sql("postgres", &sql)?;
        Ok(json!({"roles": roles.len()}))
    }

    /// Sizes of the account's databases, bytes.
    pub(crate) fn pg_sizes(&self, a: AccountArgs) -> OpResult {
        self.must(&a.account)?;
        let like = format!("{}\\_%", a.account.replace('_', "\\_"));
        let rows = self.pg_sql(
            "postgres",
            &format!("SELECT datname, pg_database_size(datname) FROM pg_database WHERE datname LIKE '{like}';"),
        )?;
        let mut out = serde_json::Map::new();
        for r in rows {
            if r.len() == 2
                && crate::db::valid_db_name(&a.account, &r[0], MAX_NAME)
                && let Ok(n) = r[1].parse::<u64>()
            {
                out.insert(r[0].clone(), json!(n));
            }
        }
        Ok(json!({"sizes": out}))
    }
}
