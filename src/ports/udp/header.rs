//! Wire constants and admission rule for the host UDP reader (T-PRT-2).

pub const DATA: u8 = 0;
pub const CLOSE: u8 = 1;
/// The largest UDP payload over IPv4.
pub const MAX_PAYLOAD: usize = 65507;

/// Both alternatives are pure. Eager boolean operators keep the MIR straight-line
/// for Anneal's symbolic executor (see verification/udp).
pub fn valid_header(kind: u8, len: u16) -> bool {
    ((kind == DATA) & (len <= MAX_PAYLOAD as u16)) | ((kind == CLOSE) & (len == 0))
}
