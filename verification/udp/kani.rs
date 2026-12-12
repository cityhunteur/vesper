//! Standalone harness. Import the same two files compiled by vesper.
#[path = "../../src/ports/udp/codec.rs"]
mod codec;
#[path = "../../src/ports/udp/header.rs"]
mod header;

// All 2^56 possible headers, including rejected inputs. Use arithmetic
// independently of Rust's endian helpers to fix the wire order.
#[kani::proof]
fn all_wire_headers() {
    let raw: [u8; 7] = kani::any();
    let [kind, a, b, c, d, hi, lo] = raw;
    let flow = (a as u32) << 24 | (b as u32) << 16 | (c as u32) << 8 | d as u32;
    let len = (hi as u16) << 8 | lo as u16;
    assert_eq!(codec::pack(kind, flow, len), raw);
    if matches!((kind, len), (0, 0..=65507) | (1, 0)) {
        assert_eq!(codec::unpack(raw), Ok((kind, flow, len)));
    } else {
        assert_eq!(codec::unpack(raw), Err((kind, len)));
    }
}

#[kani::proof]
#[kani::unwind(10)]
fn short_payloads() {
    let data: [u8; 8] = kani::any();
    let len: usize = kani::any();
    kani::assume(len <= data.len());
    let kind = if len == 0 && kani::any() { 1 } else { 0 };
    let flow = kani::any();
    let wire = codec::encode(kind, flow, &data[..len]);
    assert_eq!(wire.len(), 7 + len);
    let mut head = [0; 7];
    head.copy_from_slice(&wire[..7]);
    assert_eq!(codec::unpack(head), Ok((kind, flow, len as u16)));
    for i in 0..len {
        assert_eq!(wire[7 + i], data[i]);
    }
}
