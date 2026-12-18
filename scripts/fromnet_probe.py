#!/usr/bin/env python3
"""Diagnostic TCP listener for FromSoftware's FromNet game server (port 10901).

Dark Souls Remastered (Switch) connects to
fhd-darwin-prod.fromsoftware-game.net:10901 after the NEX/Pia setup completes.
This repo implements NEX/Pia only, so the connection currently stops here.
Run this script to confirm the console reaches FromNet and to capture the
unencrypted init packet; it does not implement FromNet.
"""

import binascii
import datetime
import socket

PORT = 10901

def main() -> None:
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("0.0.0.0", PORT))
    srv.listen(5)
    print(f"{datetime.datetime.now().isoformat()} listening on TCP {PORT}", flush=True)
    while True:
        conn, addr = srv.accept()
        print(f"{datetime.datetime.now().isoformat()} accept {addr}", flush=True)
        conn.settimeout(3.0)
        try:
            while True:
                data = conn.recv(4096)
                if not data:
                    print("  EOF", flush=True)
                    break
                print(f"  recv {len(data)} {binascii.hexlify(data).decode()}", flush=True)
        except Exception as exc:
            print(f"  err {exc}", flush=True)
        finally:
            conn.close()

if __name__ == "__main__":
    main()
