# dark-souls-nex

Private **NEX lab** for **Dark Souls Remastered** on Switch (CFW).

Built on [nextendo-nex](https://github.com/NextendoNetwork/nextendo-nex) (same core as dying-light-nex).

## Constants (from dump + RE)

| Item | Value |
|------|--------|
| Access key | **`fafa948a`** (NEX init ~0x5bb738; next to game server id in struct) |
| Game server ID | **`2c126c00`** (`0x2c126c00`) |
| Host | **`g2c126c00-lp1.s.n.srv.nintendo.net`** |
| NEX mark | `NEX_DS-4_3_1` |

## What works and what is still missing

After LoginEx issues a ticket, the client opens the secure PRUDP connection and
calls `SecureConnection::Register`. It then runs Pia's NAT check directly against
two NNCS servers (UDP probes with request types 101/102/103, plus reachability
sinkhole probes to UDP 33334/33335). An earlier, naive NNCS responder answered
everything from one IP and one port; Pia retried for ~10 s and the game showed
`login to game server failed` with no further RMC after Register.

With the responder in `nncs.go` and two distinct NNCS IPs, the verified sequence is:

1. `[DS Auth]` LoginEx -> ticket issued
2. `[PRUDP] CONNECT` -> secure connection established
3. `[DS Secure]` `SecureConnection::Register`
4. Pia NAT check:
   - five type-101 probes to primary IP:10025 (reply from primary IP:10025)
   - five type-102 probes to primary IP:10025 (reply from primary IP alternate port)
   - five type-103 probes to secondary IP:10025 (reply from secondary IP:10025)
5. Client connects to FromSoftware's **FromNet** game server
   `fhd-darwin-prod.fromsoftware-game.net:10901`.

**Known limitation:** this repository implements NEX/Pia only. Dark Souls
Remastered still requires FromSoftware's FromNet server (TCP 10901) for the
actual game-server login/matchmaking. That protocol uses XSalsa20Poly1305 with a
pre-shared key embedded in the game binary plus FlatBuffers RPC messages; there
is no open-source FromNet server here. Without it the game still reports server
login failure after NEX/Pia succeeds. The unencrypted FromNet init request is
`02 00 00 00 01 64` (size=2, opcode 0x01 Init, magic 0x64); `scripts/fromnet_probe.py`
is a diagnostic listener for that port.

Note on `natbridge`: `GetSessionURLs` expects a local/public station pair with
different addresses. On a flat LAN where the console's private and observed
addresses are identical, the bridge is skipped and station URLs still need work.

If two consoles use cloned copies of the same account, their LoginEx numeric
identity collides; a server-side per-source PID split is needed to run both at
once (not included here).

## Quick start

```powershell
git clone https://github.com/AJstylishhh/dark-souls-nex.git
cd dark-souls-nex
go mod tidy
```

### Certs

```powershell
New-Item -ItemType Directory -Path certs -Force | Out-Null
$openssl = "C:\Program Files\OpenSSL-Win64\bin\openssl.exe"
@"
[req]
default_bits = 2048
prompt = no
default_md = sha256
distinguished_name = dn
x509_extensions = v3_req
[dn]
CN = g2c126c00-lp1.s.n.srv.nintendo.net
O = DS Lab
C = US
[v3_req]
subjectAltName = @alt_names
basicConstraints = CA:FALSE
keyUsage = digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth
[alt_names]
DNS.1 = g2c126c00-lp1.s.n.srv.nintendo.net
"@ | Set-Content certs\openssl.cnf -Encoding ASCII
& $openssl req -x509 -newkey rsa:2048 -nodes -keyout certs\server.key -out certs\server.crt -days 825 -config certs\openssl.cnf
```

### Switch hosts

See `hosts-snippet.txt` -> `atmosphere/hosts/emummc.txt` or `sysmmc.txt`.

Two details matter for NNCS:
- The game resolves literal `nncs1-%.n.n.srv.nintendo.net` and
  `nncs2-%.n.n.srv.nintendo.net` names. Atmosphere rejects hosts lines containing
  `%`, so use wildcard entries `*nncs1-*` and `*nncs2-*`.
- Later entries in the hosts file win in Atmosphere's DNS:MITM, so override
  lines must come after the `*nintendo*` catch-all.

Also bind the second NNCS IP on the server host, for example:

```bash
ip addr add <SECONDARY_NNCS_IP>/32 dev eth0
```

### Run

```powershell
$env:NEXTENDO_HOST = "<LAB_IP>"
$env:ACCESS_KEY = "fafa948a"
$env:AUTH_PORT = "443"
$env:SECURE_PORT = "60010"
$env:CERT_FILE = "certs/server.crt"
$env:KEY_FILE = "certs/server.key"
$env:NEXTENDO_REQUIRE_ACCOUNT = "0"
$env:NNCS_ENABLE = "1"
$env:NNCS_IPS = "<PRIMARY_NNCS_IP>,<SECONDARY_NNCS_IP>"
$env:NNCS_NAT_FILE = "/tmp/nat_endpoints.txt"
$env:DS_TRACE = "1"
go run .
```

You should see:

```text
[DS] gameServer=2c126c00 ... accessKey=fafa948a
[DS Auth] listening :443
[DS Secure] listening :60010
[NNCS] NAT-check responder on UDP <PRIMARY_NNCS_IP>:10025
[NNCS] NAT-check responder on UDP <PRIMARY_NNCS_IP>:10125
[NNCS] alternate reply socket on UDP <PRIMARY_NNCS_IP>:<port>
[NNCS] sinkhole listener on UDP <PRIMARY_NNCS_IP>:33334
[NNCS] NAT-check responder on UDP <SECONDARY_NNCS_IP>:10025
[NNCS] NAT-check responder on UDP <SECONDARY_NNCS_IP>:10125
```

## Environment variables

See `example.env`. Relevant additions:

- `NNCS_IPS` — comma-separated NNCS server addresses (two distinct IPs).
- `NNCS_NAT_FILE` — file where observed UDP endpoints are written for natbridge.

## References

- DSR network protocol / FromNet cryptography and layout:
  https://soulsmodding.wikidot.com/topic:dsr-network-protocol
- FromNet request names and FlatBuffers notes:
  https://soulsmodding.wikidot.com/topic:dsr-server-communication
