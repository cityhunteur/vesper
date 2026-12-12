//! Cross-language test driver. Pipe these real Rust frames into the Go reader.
#[path = "../../src/ports/udp/codec.rs"]
mod codec;
#[path = "../../src/ports/udp/header.rs"]
mod header;

use std::io::{self, Write};

fn main() -> io::Result<()> {
    let mut out = io::BufWriter::new(io::stdout().lock());
    let bytes: Vec<u8> = (0..header::MAX_PAYLOAD).map(|i| i as u8).collect();
    for n in 0..=header::MAX_PAYLOAD {
        let wire = codec::encode(header::DATA, !(n as u32), &bytes[..n]);
        assert_eq!(
            codec::unpack(wire[..7].try_into().unwrap()),
            Ok((0, !(n as u32), n as u16))
        );
        out.write_all(&wire)?;
    }
    out.write_all(&codec::encode(header::CLOSE, 42, &[]))?;
    out.flush()
}
