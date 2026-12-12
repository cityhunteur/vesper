//! Pure wire operations shared by the async adapter and the Kani harness.
use super::header;

pub const HEADER_LEN: usize = 7;

pub(super) fn pack(kind: u8, flow: u32, len: u16) -> [u8; HEADER_LEN] {
    let [a, b, c, d] = flow.to_be_bytes();
    let [hi, lo] = len.to_be_bytes();
    [kind, a, b, c, d, hi, lo]
}

pub(super) fn unpack(head: [u8; HEADER_LEN]) -> Result<(u8, u32, u16), (u8, u16)> {
    let [kind, a, b, c, d, hi, lo] = head;
    let len = u16::from_be_bytes([hi, lo]);
    if !header::valid_header(kind, len) {
        return Err((kind, len));
    }
    Ok((kind, u32::from_be_bytes([a, b, c, d]), len))
}

/// Encode one frame. Callers supply DATA up to MAX_PAYLOAD or an empty CLOSE.
pub fn encode(kind: u8, flow: u32, payload: &[u8]) -> Vec<u8> {
    let mut out = Vec::with_capacity(HEADER_LEN + payload.len());
    out.extend_from_slice(&pack(kind, flow, payload.len() as u16));
    out.extend_from_slice(payload);
    out
}
