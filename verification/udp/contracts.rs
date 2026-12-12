// Verus specification for section 4.2. Sequences denote bytes, not buffers
// with an assumed maximum length. Each function below is mathematical.
pub open spec fn admits(k: u8, n: u16) -> bool {
    (k == 0 && n <= 65507) || (k == 1 && n == 0)
}

pub open spec fn octets(k: u8, f: u32, n: u16) -> Seq<u8> {
    seq![k, (f >> 24) as u8, (f >> 16) as u8, (f >> 8) as u8, f as u8,
        (n >> 8) as u8, n as u8]
}

pub open spec fn length(s: Seq<u8>) -> u16
    recommends s.len() >= 7
{
    ((s[5] as u16) << 8) | s[6] as u16
}

pub open spec fn flow_id(s: Seq<u8>) -> u32
    recommends s.len() >= 7
{
    ((s[1] as u32) << 24) | ((s[2] as u32) << 16) |
    ((s[3] as u32) << 8) | s[4] as u32
}

pub open spec fn parse(s: Seq<u8>) -> Result<(u8, u32, u16), (u8, u16)>
    recommends s.len() >= 7
{
    if admits(s[0], length(s)) {
        Ok((s[0], flow_id(s), length(s)))
    } else {
        Err((s[0], length(s)))
    }
}

// One pair of read_exact operations on a finite, error-free byte stream.
// Return the unread suffix with the frame. None denotes a fatal read error.
pub open spec fn read(s: Seq<u8>) -> Option<(u8, u32, Seq<u8>, Seq<u8>)> {
    if s.len() < 7 {
        None
    } else {
        match parse(s) {
            Err(_) => None,
            Ok((k, f, n)) => {
                let end = 7 + n as int;
                if s.len() < end {
                    None
                } else {
                    Some((k, f, s.subrange(7, end), s.subrange(end, s.len() as int)))
                }
            }
        }
    }
}

proof fn inverse(f: u32, n: u16)
    ensures
        (((((f >> 24) as u8) as u32) << 24) | ((((f >> 16) as u8) as u32) << 16) |
          ((((f >> 8) as u8) as u32) << 8) | ((f as u8) as u32)) == f,
        (((((n >> 8) as u8) as u16) << 8) | ((n as u8) as u16)) == n,
{
    assert(((((f >> 24) as u8 as u32) << 24) | ((f >> 16) as u8 as u32) << 16 |
        ((f >> 8) as u8 as u32) << 8 | (f as u8 as u32)) == f) by(bit_vector);
    assert((((n >> 8) as u8 as u16) << 8 | (n as u8 as u16)) == n) by(bit_vector);
}

proof fn round_trip(k: u8, f: u32, bytes: Seq<u8>, tail: Seq<u8>)
    requires bytes.len() <= 65507, admits(k, bytes.len() as u16)
    ensures read(octets(k, f, bytes.len() as u16) + bytes + tail) == Some((k, f, bytes, tail))
{
    let n = bytes.len() as u16;
    let s = octets(k, f, n) + bytes + tail;
    inverse(f, n);
    assert(parse(s) == Ok((k, f, n)));
    assert(s.subrange(7, 7 + bytes.len() as int) =~= bytes);
    assert(s.subrange(7 + bytes.len() as int, s.len() as int) =~= tail);
}

proof fn reject(s: Seq<u8>)
    requires s.len() < 7 || !admits(s[0], length(s)) || s.len() < 7 + length(s) as int
    ensures read(s).is_none()
{}

// The reader uses only the first seven bytes to determine how much to read.
// This bridges the actual unpack postcondition to the stream specification.
proof fn split_input(h: [u8; 7], rest: Seq<u8>)
    ensures
        parse(h@ + rest) == parse(h@),
        read(h@ + rest) == match parse(h@) {
            Err(_) => None,
            Ok((k, f, n)) => if rest.len() < n {
                None
            } else {
                Some((k, f, rest.take(n as int), rest.skip(n as int)))
            },
        },
{
    let s = h@ + rest;
    let n = length(h@) as int;
    if n <= rest.len() {
        assert(s.subrange(7, 7 + n) =~= rest.take(n));
        assert(s.subrange(7 + n, s.len() as int) =~= rest.skip(n));
    }
}

// Arithmetic interface shared with the Go codec contracts.
proof fn network_order(a: u8, b: u8, c: u8, d: u8, hi: u8, lo: u8)
    ensures
        (((a as u32) << 24) | ((b as u32) << 16) | ((c as u32) << 8) | d as u32)
          == a as int * 16777216 + b as int * 65536 + c as int * 256 + d as int,
        (((hi as u16) << 8) | lo as u16) == hi as int * 256 + lo as int,
{
    assert((((a as u32) << 24) | ((b as u32) << 16) | ((c as u32) << 8) | d as u32)
        == add(add(add(mul(a as u32,16777216u32),mul(b as u32,65536u32)),mul(c as u32,256u32)),d as u32)) by(bit_vector);
    assert((((hi as u16) << 8) | lo as u16)
        == add(mul(hi as u16,256u16),lo as u16)) by(bit_vector);
}

// The same relations appear as postconditions on Go encode and unpack.
// This definition uses base-256 arithmetic independently of the Rust shifts.
pub open spec fn go_frame(w: Seq<u8>, k: u8, f: u32, p: Seq<u8>) -> bool {
    &&& w.len() == 7 + p.len()
    &&& w[0] == k
    &&& f == w[1] as int * 16777216 + w[2] as int * 65536 + w[3] as int * 256 + w[4] as int
    &&& p.len() == w[5] as int * 256 + w[6] as int
    &&& forall|i: int| 0 <= i < p.len() ==> #[trigger] w[i + 7] == p[i]
}

// Both directions over all finite payloads and arbitrary subsequent traffic.
proof fn rust_to_go(k: u8, f: u32, p: Seq<u8>)
    requires p.len() <= 65507, admits(k, p.len() as u16)
    ensures go_frame(octets(k, f, p.len() as u16) + p, k, f, p)
{
    let n = p.len() as u16;
    let w = octets(k, f, n) + p;
    inverse(f, n);
    network_order(w[1], w[2], w[3], w[4], w[5], w[6]);
    assert forall|i: int| 0 <= i < p.len() implies #[trigger] w[i + 7] == p[i] by {}
}

proof fn go_to_rust(w: Seq<u8>, k: u8, f: u32, p: Seq<u8>, tail: Seq<u8>)
    requires go_frame(w, k, f, p), p.len() <= 65507, admits(k, p.len() as u16)
    ensures read(w + tail) == Some((k, f, p, tail))
{
    let s = w + tail;
    let end = w.len() as int;
    network_order(w[1], w[2], w[3], w[4], w[5], w[6]);
    assert(parse(s) == Ok((k, f, p.len() as u16)));
    assert(s.subrange(7, end) =~= p) by {
        assert forall|i: int| 0 <= i < p.len() implies s.subrange(7, end)[i] == p[i] by {
            assert(w[i + 7] == p[i]);
        }
    }
    assert(s.subrange(end, s.len() as int) =~= tail);
}
