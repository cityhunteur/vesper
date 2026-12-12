"""Smoke-test the real relay over stdio with a loopback UDP endpoint."""

from pathlib import Path
import select
import signal
import socket
import struct
import subprocess
import os

FRAME = struct.Struct("!BIH")


def run():
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as endpoint:
        endpoint.bind(("127.0.0.1", 0))
        endpoint.settimeout(5)
        proc = subprocess.Popen(
            [Path("target/verification/relay"), str(endpoint.getsockname()[1])],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
        )
        try:
            for flow in (1, 2):
                if flow == 2:
                    # No reader of the reply, while the relay still has an open stdin.
                    proc.stdout.close()
                request = FRAME.pack(0, flow, 4) + b"ping"
                proc.stdin.write(request)
                proc.stdin.flush()
                payload, peer = endpoint.recvfrom(128)
                if payload != b"ping":
                    raise ValueError("corrupt guest request")
                endpoint.sendto(b"pong", peer)
                if flow == 1:
                    if (
                        not select.select([proc.stdout], [], [], 5)[0]
                        or os.read(proc.stdout.fileno(), 11)
                        != FRAME.pack(0, 1, 4) + b"pong"
                    ):
                        raise ValueError("missing or corrupt guest reply")
            # Unix can terminate the process with SIGPIPE on stdout.
            if proc.wait(timeout=5) not in (0, -signal.SIGPIPE):
                raise ValueError(f"unexpected relay exit {proc.returncode}")
        finally:
            if proc.poll() is None:
                proc.kill()
            proc.wait()
            proc.stdin.close()
            proc.stdout.close()
    print("relay round trip and write-half shutdown passed")


if __name__ == "__main__":
    run()
