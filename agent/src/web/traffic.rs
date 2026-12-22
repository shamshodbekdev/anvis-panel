//! Sites' traffic. nginx writes one line per request to the traffic log
//! (`log_format … '$server_name $request_length $bytes_sent'`, included in every site, as the
//! previous panel's layout already does); web.traffic hands anvisd the bytes per server name.
//!
//! Each call reads (and removes) the file it set aside on the previous call, then sets the
//! current log aside and has nginx open a new one. A worker still writing to the old file
//! when it is set aside has long switched by the next call, so no line is lost or counted
//! twice; the numbers arrive one call late.

use crate::ops::Ops;
use crate::proto::{OpResult, failed};
use crate::sys::Sys;
use serde_json::{Map, Value, json};
use std::collections::BTreeMap;
use std::fs;
use std::io::{BufRead, BufReader};
use std::path::PathBuf;

/// Bytes per server name in a traffic log: request plus response. Lines that are not
/// `name in out`, or whose name is no domain (the default server's `_`, an address), are
/// counted as skipped.
pub(crate) fn sum_traffic(r: impl BufRead, hosts: &mut BTreeMap<String, u64>) -> (u64, u64) {
    let (mut lines, mut skipped) = (0u64, 0u64);
    for line in r.split(b'\n') {
        let Ok(line) = line else { break };
        if line.is_empty() {
            continue;
        }
        lines += 1;
        let s = String::from_utf8_lossy(&line);
        let f: Vec<&str> = s.split_ascii_whitespace().collect();
        let parsed = match f.as_slice() {
            [n, i, o] => i
                .parse::<u64>()
                .ok()
                .zip(o.parse::<u64>().ok())
                .map(|(i, o)| (n.to_ascii_lowercase(), i + o)),
            _ => None,
        };
        match parsed {
            // a name, not an address (whose labels are all digits)
            Some((n, b))
                if super::valid_domain(&n, false)
                    && !n
                        .rsplit('.')
                        .next()
                        .is_some_and(|l| l.bytes().all(|c| c.is_ascii_digit())) =>
            {
                let e = hosts.entry(n).or_default();
                *e = e.saturating_add(b);
            }
            _ => skipped += 1,
        }
    }
    (lines, skipped)
}

impl<S: Sys> Ops<S> {
    pub fn web_traffic(&self) -> OpResult {
        let log = PathBuf::from(&self.cfg.web.traffic_log);
        let mut aside = log.clone().into_os_string();
        aside.push(".work");
        let aside = PathBuf::from(aside);
        let mut hosts = BTreeMap::new();
        let (mut lines, mut skipped) = (0, 0);
        if let Ok(f) = fs::File::open(&aside) {
            (lines, skipped) = sum_traffic(BufReader::new(f), &mut hosts);
            fs::remove_file(&aside).map_err(|e| failed(format!("{}: {e}", aside.display())))?;
        }
        // what was counted is handed over even when setting the log aside fails (the next
        // call tries again): the counted file is gone, its numbers must not be
        let mut pending = fs::metadata(&log).map(|m| m.len() > 0).unwrap_or(false);
        let mut rotate_error = None;
        if pending {
            if let Err(e) = fs::rename(&log, &aside) {
                rotate_error = Some(format!("{}: {e}", log.display()));
                pending = false;
            } else {
                let w = &self.cfg.web;
                // nginx creates the log again on reopen; a stopped nginx writes nothing meanwhile
                if self.sys.children(&w.nginx_pid).is_some()
                    && let Err(e) = self.sys.run(&[&w.nginx, "-s", "reopen"], None)
                {
                    rotate_error = Some(format!("nginx -s reopen: {}", e.message));
                }
            }
        }
        let hosts: Map<String, Value> = hosts.into_iter().map(|(k, v)| (k, json!(v))).collect();
        let mut out =
            json!({"hosts": hosts, "lines": lines, "skipped": skipped, "pending": pending});
        if let Some(e) = rotate_error {
            out["rotate_error"] = json!(e);
        }
        Ok(out)
    }
}

#[cfg(test)]
mod t {
    use super::*;

    #[test]
    fn traffic_lines() {
        let mut h = BTreeMap::new();
        let log = "a.uz 100 2000\nA.UZ 1 9\n_ 50 50\nb.example.com 0 300\nbroken line\n\n127.0.0.1 1 1\nc.uz x 1\n";
        assert_eq!(sum_traffic(log.as_bytes(), &mut h), (7, 4));
        assert_eq!(h.get("a.uz"), Some(&2110));
        assert_eq!(h.get("b.example.com"), Some(&300));
        assert_eq!(h.len(), 2);
    }
}
