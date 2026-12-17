//! DNS zones in PowerDNS (generic MySQL backend), through the server's own MySQL client
//! like the databases. PowerDNS is the record of truth: the panel keeps only which
//! account owns which zone and reads the records from here.
//! Every name is checked: a zone is a plain host name, a record lives inside its zone,
//! and a record id must belong to the zone it is given with. The SOA record is the
//! agent's: it is made with the zone and its serial goes up with every change.

use crate::ops::Ops;
use crate::proto::{Code, OpError, OpResult, invalid, not_found};
use crate::sys::Sys;
use serde::Deserialize;
use serde_json::json;
use std::net::{Ipv4Addr, Ipv6Addr};

#[derive(Clone, Debug)]
pub struct DnsConfig {
    /// PowerDNS's database (gmysql-dbname).
    pub database: String,
}

impl Default for DnsConfig {
    fn default() -> Self {
        DnsConfig {
            database: "powerdns".into(),
        }
    }
}

pub const TYPES: &[&str] = &["A", "AAAA", "CNAME", "MX", "TXT", "NS", "SRV", "CAA"];

#[derive(Deserialize, Clone, Debug)]
#[serde(deny_unknown_fields)]
pub struct Record {
    pub name: String,
    #[serde(rename = "type")]
    pub rtype: String,
    pub content: String,
    #[serde(default = "default_ttl")]
    pub ttl: u32,
    #[serde(default)]
    pub prio: u16,
}

fn default_ttl() -> u32 {
    3600
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ZoneArgs {
    pub zone: String,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct CreateArgs {
    pub zone: String,
    /// The primary name server and the responsible mailbox (as a name: hostmaster.example.uz).
    pub primary: String,
    pub hostmaster: String,
    pub serial: u32,
    #[serde(default)]
    pub records: Vec<Record>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SetArgs {
    pub zone: String,
    /// The record to change; none: a new record.
    #[serde(default)]
    pub id: Option<u64>,
    pub record: Record,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DeleteArgs {
    pub zone: String,
    pub id: u64,
}

fn label_ok(l: &str, extra: bool) -> bool {
    !l.is_empty()
        && l.len() <= 63
        && !l.starts_with('-')
        && !l.ends_with('-')
        && l.bytes().all(|c| {
            c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'-' || (extra && c == b'_')
        })
}

/// A zone: lower-case labels of letters, digits and '-', at least two, at most 253.
pub fn valid_zone(z: &str) -> bool {
    z.len() <= 253 && z.split('.').count() >= 2 && z.split('.').all(|l| label_ok(l, false))
}

/// A host name a record points to (MX, CNAME, NS, SRV target).
fn valid_host(h: &str) -> bool {
    let h = h.strip_suffix('.').unwrap_or(h);
    h.len() <= 253 && h.split('.').count() >= 2 && h.split('.').all(|l| label_ok(l, true))
}

/// A record's name: the zone itself or a name inside it; labels may hold '_'
/// (_dmarc, DKIM selectors), the first may be '*'.
pub fn valid_record_name(zone: &str, name: &str) -> bool {
    if name == zone {
        return true;
    }
    let Some(sub) = name.strip_suffix(zone).and_then(|s| s.strip_suffix('.')) else {
        return false;
    };
    name.len() <= 253
        && sub
            .split('.')
            .enumerate()
            .all(|(i, l)| (i == 0 && l == "*") || label_ok(l, true))
}

/// Text without control characters (and so without tabs or line breaks).
fn plain(s: &str, max: usize) -> bool {
    !s.is_empty() && s.len() <= max && !s.chars().any(char::is_control)
}

pub fn check_record(zone: &str, r: &Record) -> Result<(), OpError> {
    if !valid_record_name(zone, &r.name) {
        return Err(invalid(format!("{:?} is not a name in {zone}", r.name)));
    }
    if !TYPES.contains(&r.rtype.as_str()) {
        return Err(invalid(format!("record type {:?} is not offered", r.rtype)));
    }
    if !(60..=604_800).contains(&r.ttl) {
        return Err(invalid("TTL is from 60 to 604800 seconds"));
    }
    let c = r.content.as_str();
    let ok = match r.rtype.as_str() {
        "A" => c.parse::<Ipv4Addr>().is_ok(),
        "AAAA" => c.parse::<Ipv6Addr>().is_ok(),
        "CNAME" | "NS" | "MX" => valid_host(c),
        // "weight port target"
        "SRV" => {
            let f: Vec<&str> = c.split(' ').collect();
            f.len() == 3
                && f[0].parse::<u16>().is_ok()
                && f[1].parse::<u16>().is_ok()
                && (f[2] == "." || valid_host(f[2]))
        }
        // flags tag "value"
        "CAA" => {
            let f: Vec<&str> = c.splitn(3, ' ').collect();
            f.len() == 3
                && f[0].parse::<u8>().is_ok()
                && ["issue", "issuewild", "iodef"].contains(&f[1])
                && f[2].len() >= 2
                && f[2].starts_with('"')
                && f[2].ends_with('"')
                && plain(f[2], 255)
        }
        // one or more quoted strings, as PowerDNS keeps them
        "TXT" => plain(c, 4096) && c.starts_with('"') && c.ends_with('"') && c.len() >= 2,
        _ => false,
    };
    if !ok {
        return Err(invalid(format!("{c:?} is not a valid {} value", r.rtype)));
    }
    if r.rtype == "CNAME" && r.name == zone {
        return Err(invalid("the zone itself cannot be a CNAME"));
    }
    Ok(())
}

/// A string literal for MySQL (the values are checked plain text already).
fn lit(s: &str) -> String {
    format!("'{}'", s.replace('\\', "\\\\").replace('\'', "\\'"))
}

impl<S: Sys> Ops<S> {
    fn dns_sql(&self, statements: &str) -> Result<Vec<Vec<String>>, OpError> {
        let db = &self.cfg.dns.database;
        self.sql(&format!("USE `{db}`;\n{statements}"))
    }

    /// The zone's id in PowerDNS.
    fn zone_id(&self, zone: &str) -> Result<u64, OpError> {
        if !valid_zone(zone) {
            return Err(invalid(format!("{zone:?} is not a zone name")));
        }
        let rows = self.dns_sql(&format!(
            "SELECT id FROM domains WHERE name = {};",
            lit(zone)
        ))?;
        rows.first()
            .and_then(|r| r.first())
            .and_then(|v| v.parse().ok())
            .ok_or_else(|| not_found(format!("no zone {zone}")))
    }

    fn records(&self, id: u64) -> Result<Vec<serde_json::Value>, OpError> {
        let rows = self.dns_sql(&format!(
            "SELECT id, name, type, ttl, IFNULL(prio, 0), content FROM records \
             WHERE domain_id = {id} AND type IS NOT NULL ORDER BY name, type, content;"
        ))?;
        Ok(rows
            .into_iter()
            .filter(|r| r.len() == 6)
            .map(|r| {
                json!({"id": r[0].parse::<u64>().unwrap_or(0), "name": r[1], "type": r[2],
                       "ttl": r[3].parse::<u32>().unwrap_or(0), "prio": r[4].parse::<u16>().unwrap_or(0),
                       "content": r[5]})
            })
            .collect())
    }

    pub(crate) fn dns_zone_get(&self, a: ZoneArgs) -> OpResult {
        let id = self.zone_id(&a.zone)?;
        Ok(json!({"records": self.records(id)?}))
    }

    /// SQL that raises the SOA serial by one (in the same transaction as the change).
    fn bump_serial(&self, id: u64) -> Result<String, OpError> {
        let rows = self.dns_sql(&format!(
            "SELECT id, content FROM records WHERE domain_id = {id} AND type = 'SOA' LIMIT 1;"
        ))?;
        let Some(r) = rows.into_iter().find(|r| r.len() == 2) else {
            return Ok(String::new()); // a zone without SOA (not the panel's own): no serial
        };
        let mut f: Vec<String> = r[1].split(' ').map(str::to_owned).collect();
        if f.len() < 3 {
            return Ok(String::new());
        }
        let serial: u32 = f[2].parse().unwrap_or(0);
        f[2] = serial.wrapping_add(1).max(1).to_string();
        Ok(format!(
            "UPDATE records SET content = {} WHERE id = {};\n",
            lit(&f.join(" ")),
            r[0]
        ))
    }

    fn insert(id: u64, r: &Record) -> String {
        format!(
            "INSERT INTO records (domain_id, name, type, content, ttl, prio, disabled, auth) \
             VALUES ({id}, {}, {}, {}, {}, {}, 0, 1);\n",
            lit(&r.name),
            lit(&r.rtype),
            lit(&r.content),
            r.ttl,
            r.prio
        )
    }

    /// A name with a CNAME holds nothing else, and a CNAME is not added to a name that
    /// holds something (except the record being changed).
    fn cname_conflict(&self, id: u64, r: &Record, except: Option<u64>) -> Result<(), OpError> {
        let rows = self.dns_sql(&format!(
            "SELECT id, type FROM records WHERE domain_id = {id} AND name = {} AND type IS NOT NULL;",
            lit(&r.name)
        ))?;
        let others: Vec<&Vec<String>> = rows
            .iter()
            .filter(|x| x.len() == 2 && Some(x[0].parse::<u64>().unwrap_or(0)) != except)
            .collect();
        if (r.rtype == "CNAME" && !others.is_empty()) || others.iter().any(|x| x[1] == "CNAME") {
            return Err(OpError::new(
                Code::Exists,
                format!(
                    "{} has a CNAME or other records: a CNAME stands alone",
                    r.name
                ),
            ));
        }
        Ok(())
    }

    pub(crate) fn dns_zone_create(&self, a: CreateArgs) -> OpResult {
        if !valid_zone(&a.zone) {
            return Err(invalid(format!("{:?} is not a zone name", a.zone)));
        }
        if !valid_host(&a.primary) || !valid_host(&a.hostmaster) {
            return Err(invalid("the SOA names are not host names"));
        }
        for r in &a.records {
            check_record(&a.zone, r)?;
        }
        if self.zone_id(&a.zone).is_ok() {
            return Err(OpError::new(
                Code::Exists,
                format!("zone {} exists", a.zone),
            ));
        }
        let soa = Record {
            name: a.zone.clone(),
            rtype: "SOA".into(),
            content: format!(
                "{} {} {} 10800 3600 604800 3600",
                a.primary, a.hostmaster, a.serial
            ),
            ttl: 3600,
            prio: 0,
        };
        let mut sql = format!(
            "START TRANSACTION;\nINSERT INTO domains (name, type) VALUES ({}, 'NATIVE');\n\
             SET @d = LAST_INSERT_ID();\n",
            lit(&a.zone)
        );
        for r in std::iter::once(&soa).chain(a.records.iter()) {
            sql += &Self::insert(0, r).replace("VALUES (0,", "VALUES (@d,");
        }
        sql += "COMMIT;\n";
        self.dns_sql(&sql)?;
        Ok(json!({}))
    }

    pub(crate) fn dns_record_set(&self, a: SetArgs) -> OpResult {
        check_record(&a.zone, &a.record)?;
        let id = self.zone_id(&a.zone)?;
        if let Some(rid) = a.id
            && !self.has_record(id, rid)?
        {
            return Err(not_found(format!("no record {rid} in {}", a.zone)));
        }
        self.cname_conflict(id, &a.record, a.id)?;
        let r = &a.record;
        let bump = self.bump_serial(id)?;
        let (sql, tail) = match a.id {
            Some(rid) => (
                format!(
                    "UPDATE records SET name = {}, type = {}, content = {}, ttl = {}, prio = {} \
                     WHERE id = {rid} AND domain_id = {id} AND type <> 'SOA';\n",
                    lit(&r.name),
                    lit(&r.rtype),
                    lit(&r.content),
                    r.ttl,
                    r.prio
                ),
                rid,
            ),
            None => (Self::insert(id, r) + "SELECT LAST_INSERT_ID();\n", 0),
        };
        // the change first (its answer is the first row), then the serial, in one transaction
        let rows = self.dns_sql(&format!("START TRANSACTION;\n{sql}{bump}COMMIT;\n"))?;
        let first: u64 = rows
            .first()
            .and_then(|r| r.first())
            .and_then(|v| v.parse().ok())
            .unwrap_or(0);
        Ok(json!({"id": if a.id.is_some() { tail } else { first }}))
    }

    fn has_record(&self, zone_id: u64, rid: u64) -> Result<bool, OpError> {
        Ok(!self
            .dns_sql(&format!(
                "SELECT id FROM records WHERE id = {rid} AND domain_id = {zone_id} AND type <> 'SOA';"
            ))?
            .is_empty())
    }

    pub(crate) fn dns_record_delete(&self, a: DeleteArgs) -> OpResult {
        let id = self.zone_id(&a.zone)?;
        if !self.has_record(id, a.id)? {
            return Err(not_found(format!("no record {} in {}", a.id, a.zone)));
        }
        let bump = self.bump_serial(id)?;
        self.dns_sql(&format!(
            "START TRANSACTION;\nDELETE FROM records WHERE id = {} AND domain_id = {id} AND type <> 'SOA';\n{bump}COMMIT;\n",
            a.id
        ))?;
        Ok(json!({}))
    }

    pub(crate) fn dns_zone_remove(&self, a: ZoneArgs) -> OpResult {
        let id = match self.zone_id(&a.zone) {
            Ok(id) => id,
            Err(e) if e.code == Code::NotFound => return Ok(json!({"removed": false})),
            Err(e) => return Err(e),
        };
        self.dns_sql(&format!(
            "START TRANSACTION;\nDELETE FROM records WHERE domain_id = {id};\n\
             DELETE FROM domainmetadata WHERE domain_id = {id};\n\
             DELETE FROM cryptokeys WHERE domain_id = {id};\n\
             DELETE FROM domains WHERE id = {id};\nCOMMIT;\n"
        ))?;
        Ok(json!({"removed": true}))
    }
}
