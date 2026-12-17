//! Wire format: one JSON request per line, one JSON response per line.
//!
//! ```text
//! → {"id":"7","node":"local","op":"account.lock","args":{"name":"uxs1"}}
//! ← {"id":"7","ok":true,"result":{}}
//! ← {"id":"7","ok":false,"error":{"code":"not_found","message":"no such account: uxs1"}}
//! ```

use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::fmt;

/// The largest request line the agent reads.
pub const MAX_REQUEST: usize = 64 * 1024;

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Request {
    #[serde(default)]
    pub id: String,
    /// The node the operation is meant for; an agent refuses work for another node.
    #[serde(default)]
    pub node: String,
    pub op: String,
    #[serde(default)]
    pub args: Value,
}

#[derive(Debug, Serialize)]
pub struct Response {
    pub id: String,
    pub ok: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub result: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<OpError>,
}

/// Stable error codes: the control plane maps them to its own errors.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Code {
    /// The arguments are malformed or out of range.
    Invalid,
    /// The object does not exist.
    NotFound,
    /// The object exists and is not one the agent may take over.
    Exists,
    /// A safety rule forbids the operation (system account, path outside the allowed tree…).
    Refused,
    /// A system command or call failed.
    Failed,
    /// Too many operations in flight; retry later.
    Busy,
    /// Unknown operation or wrong node.
    Unsupported,
}

#[derive(Debug, Clone, Serialize)]
pub struct OpError {
    pub code: Code,
    pub message: String,
}

impl OpError {
    pub fn new(code: Code, message: impl Into<String>) -> Self {
        OpError {
            code,
            message: message.into(),
        }
    }
}

impl fmt::Display for OpError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{:?}: {}", self.code, self.message)
    }
}

impl std::error::Error for OpError {}

pub type OpResult = Result<Value, OpError>;

pub fn invalid(msg: impl Into<String>) -> OpError {
    OpError::new(Code::Invalid, msg)
}
pub fn refused(msg: impl Into<String>) -> OpError {
    OpError::new(Code::Refused, msg)
}
pub fn failed(msg: impl Into<String>) -> OpError {
    OpError::new(Code::Failed, msg)
}
pub fn not_found(msg: impl Into<String>) -> OpError {
    OpError::new(Code::NotFound, msg)
}

/// Decodes typed arguments; unknown fields are an error, so a typo never passes silently.
pub fn args<T: serde::de::DeserializeOwned>(v: Value) -> Result<T, OpError> {
    serde_json::from_value(v).map_err(|e| invalid(format!("arguments: {e}")))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn request_rejects_unknown_fields() {
        assert!(serde_json::from_str::<Request>(r#"{"op":"ping","shell":"rm -rf /"}"#).is_err());
        let r: Request = serde_json::from_str(r#"{"op":"ping"}"#).unwrap();
        assert_eq!(r.op, "ping");
    }

    #[test]
    fn error_codes_are_snake_case() {
        let e = serde_json::to_string(&OpError::new(Code::NotFound, "x")).unwrap();
        assert_eq!(e, r#"{"code":"not_found","message":"x"}"#);
    }
}
