//! Where a published port listens and which peers it serves (D-126, TD-109).

use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use tokio::net::TcpListener;

/// The first port a process without privilege can bind on a loopback address (macOS and Linux).
pub const FIRST_OPEN_PORT: u16 = 1024;

/// Where a published port listens (D-126, TD-109). macOS refuses a bind of `127.0.0.1:80` without privilege and
/// allows `0.0.0.0:80`, so a port below 1024 that the loopback address refuses is bound on all addresses of the same
/// family; the forwarders then serve loopback peers only (`is_loopback_peer`). The flag is true for such a listener.
pub fn bind_with_fallback<T>(
    addr: SocketAddr,
    bind: impl Fn(SocketAddr) -> std::io::Result<T>,
) -> std::io::Result<(T, SocketAddr, bool)> {
    match bind(addr) {
        Err(err)
            if err.kind() == std::io::ErrorKind::PermissionDenied
                && addr.port() < FIRST_OPEN_PORT
                && addr.ip().is_loopback() =>
        {
            let any = match addr.ip() {
                IpAddr::V4(_) => IpAddr::V4(Ipv4Addr::UNSPECIFIED),
                IpAddr::V6(_) => IpAddr::V6(std::net::Ipv6Addr::UNSPECIFIED),
            };
            let any = SocketAddr::new(any, addr.port());
            // The first error is the one to report when the second bind fails for another reason than a taken port.
            bind(any).map(|t| (t, any, true)).map_err(|second| {
                std::io::Error::new(second.kind(), format!("{err}; on {any}: {second}"))
            })
        }
        other => other.map(|t| (t, addr, false)),
    }
}

/// True for a peer on this host's loopback, also as an IPv4 address mapped into IPv6. A listener on all addresses
/// serves no other peer: a client that uses one of the Mac's other addresses, from the Mac or the network, is closed.
pub fn is_loopback_peer(peer: &SocketAddr) -> bool {
    peer.ip().to_canonical().is_loopback()
}

/// A TCP listener for a published port, as `TcpListener::bind` makes one (address reuse on).
pub fn bind_tcp(addr: SocketAddr) -> std::io::Result<TcpListener> {
    let sock = socket2::Socket::new(
        socket2::Domain::for_address(addr),
        socket2::Type::STREAM,
        Some(socket2::Protocol::TCP),
    )?;
    sock.set_reuse_address(true)?;
    sock.set_nonblocking(true)?;
    sock.bind(&addr.into())?;
    sock.listen(1024)?;
    TcpListener::from_std(sock.into())
}

#[cfg(test)]
mod tests {
    use super::*;

    /// D-126: a port below 1024 that a loopback address refuses goes to all addresses; nothing else does.
    #[test]
    fn a_refused_low_port_is_bound_on_all_addresses() {
        use std::io::{Error, ErrorKind};
        let refuse_loopback = |a: SocketAddr| {
            if a.ip().is_loopback() {
                Err(Error::from(ErrorKind::PermissionDenied))
            } else {
                Ok(a)
            }
        };
        let lo80: SocketAddr = "127.0.0.1:80".parse().unwrap();
        let (bound, addr, all) = bind_with_fallback(lo80, refuse_loopback).unwrap();
        assert_eq!(
            (bound, addr, all),
            (
                "0.0.0.0:80".parse().unwrap(),
                "0.0.0.0:80".parse().unwrap(),
                true
            )
        );
        let (_, addr, all) =
            bind_with_fallback("[::1]:443".parse().unwrap(), refuse_loopback).unwrap();
        assert_eq!((addr, all), ("[::]:443".parse().unwrap(), true));
        // A port a process may bind is never moved, whatever the error.
        let high =
            bind_with_fallback("127.0.0.1:8080".parse().unwrap(), refuse_loopback).unwrap_err();
        assert_eq!(high.kind(), ErrorKind::PermissionDenied);
        // A taken port stays a conflict.
        let taken = bind_with_fallback(lo80, |_| Err::<(), _>(Error::from(ErrorKind::AddrInUse)))
            .unwrap_err();
        assert_eq!(taken.kind(), ErrorKind::AddrInUse);
        // A bind that works is not moved.
        let (_, addr, all) = bind_with_fallback(lo80, Ok).unwrap();
        assert_eq!((addr, all), (lo80, false));
        // Both refused: the report names both.
        let both = bind_with_fallback(lo80, |a| {
            Err::<(), _>(Error::from(if a.ip().is_loopback() {
                ErrorKind::PermissionDenied
            } else {
                ErrorKind::AddrInUse
            }))
        })
        .unwrap_err();
        assert_eq!(both.kind(), ErrorKind::AddrInUse);
        assert!(both.to_string().contains("on 0.0.0.0:80"));
    }

    #[test]
    fn only_loopback_peers_are_served() {
        for (peer, want) in [
            ("127.0.0.1:5000", true),
            ("127.8.9.1:5000", true),
            ("[::1]:5000", true),
            ("[::ffff:127.0.0.1]:5000", true),
            ("192.168.1.20:5000", false),
            ("[::ffff:192.168.1.20]:5000", false),
            ("[fe80::1]:5000", false),
            ("0.0.0.0:5000", false),
        ] {
            assert_eq!(is_loopback_peer(&peer.parse().unwrap()), want, "{peer}");
        }
    }
}
