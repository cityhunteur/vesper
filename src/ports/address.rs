//! Pure address decisions shared by the bind planner and proof harness.
use std::net::{IpAddr, SocketAddr};

/// Wildcard Docker bindings inherit the configured address. Check that
/// address just as strictly as an explicit host address.
pub(super) fn plan(default: IpAddr, requested: Option<IpAddr>, port: u16) -> Option<SocketAddr> {
    let ip = requested.unwrap_or(default);
    ip.is_loopback().then(|| SocketAddr::new(ip, port))
}

/// True for a peer on this host's loopback, also as an IPv4 address mapped into IPv6. A listener on all addresses
/// serves no other peer: a client that uses one of the Mac's other addresses, from the Mac or the network, is closed.
pub fn is_loopback_peer(peer: &SocketAddr) -> bool {
    peer.ip().to_canonical().is_loopback()
}
