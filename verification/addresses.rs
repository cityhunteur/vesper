//! T-PRT-1. Check production address decisions against wire prefixes.
#[path = "../src/ports/address.rs"]
mod address;

use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr, SocketAddrV6};

fn any_ip() -> IpAddr {
    if kani::any() {
        IpAddr::V4(Ipv4Addr::from(kani::any::<[u8; 4]>()))
    } else {
        IpAddr::V6(Ipv6Addr::from(kani::any::<[u8; 16]>()))
    }
}

fn local(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => v4.octets()[0] == 127,
        IpAddr::V6(v6) => u128::from_be_bytes(v6.octets()) == 1,
    }
}

#[kani::proof]
fn binding_addresses() {
    let default = any_ip();
    let port = kani::any();
    let requested = if kani::any() { Some(any_ip()) } else { None };
    let selected = match requested {
        Some(ip) => ip,
        None => default,
    };
    let target = address::plan(default, requested, port);
    assert_eq!(target.is_some(), local(selected));
    if let Some(addr) = target {
        assert_eq!(addr.ip(), selected);
        assert_eq!(addr.port(), port);
    }
}

#[kani::proof]
fn peer_addresses() {
    let ip = any_ip();
    let (peer, mapped) = match ip {
        IpAddr::V4(_) => (SocketAddr::new(ip, kani::any()), false),
        IpAddr::V6(v6) => (
            SocketAddr::V6(SocketAddrV6::new(v6, kani::any(), kani::any(), kani::any())),
            u128::from_be_bytes(v6.octets()) >> 24 == 0xffff7f,
        ),
    };
    assert_eq!(address::is_loopback_peer(&peer), local(ip) || mapped);
}
