//! Pure wire operations shared by the async adapter and the Kani harness.
use super::header;

pub const HEADER_LEN: usize = 7;

pub(super) fn pack(kind: u8, flow: u32, len: u16) -> [u8; HEADER_LEN] {
    // Explicit big-endian fields let the verifier check both directions
    // without assuming contracts for the standard endian helpers.
    [
        kind,
        (flow >> 24) as u8,
        (flow >> 16) as u8,
        (flow >> 8) as u8,
        flow as u8,
        (len >> 8) as u8,
        len as u8,
    ]
}

pub(super) fn unpack(head: [u8; HEADER_LEN]) -> Result<(u8, u32, u16), (u8, u16)> {
    let [kind, a, b, c, d, hi, lo] = head;
    let len = ((hi as u16) << 8) | lo as u16;
    if !header::valid_header(kind, len) {
        return Err((kind, len));
    }
    let flow = ((a as u32) << 24) | ((b as u32) << 16) | ((c as u32) << 8) | d as u32;
    Ok((kind, flow, len))
}

/// Encode one frame. Callers supply DATA up to MAX_PAYLOAD or an empty CLOSE.
pub fn encode(kind: u8, flow: u32, payload: &[u8]) -> Vec<u8> {
    let mut out = Vec::with_capacity(HEADER_LEN + payload.len());
    out.extend_from_slice(&pack(kind, flow, payload.len() as u16));
    out.extend_from_slice(payload);
    out
}
