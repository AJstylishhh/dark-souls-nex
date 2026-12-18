package main

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

// Pia NAT-check (NNCS) responder for Dark Souls Remastered (Switch).
//
// After NEX LoginEx, secure PRUDP CONNECT and SecureConnection::Register, Pia
// probes two NNCS servers to classify NAT mapping/filtering. The client sends
// 16-byte UDP probes (four big-endian uint32 fields; request types 1-5 and
// 101-103 have been observed in the wild). The reply echoes the request type
// and carries the client's observed UDP endpoint plus the responding server's
// address. Certain request types must be answered from a *different port* or
// from a *different server IP* for the classification to complete; a naive
// single-socket echo makes Pia retry for ~10 s and the game then reports
// "login to game server failed" even though NEX itself succeeded.
//
// Two distinct NNCS IPs are therefore required. Configure them with NNCS_IPS
// (comma-separated) and make sure all addresses are bound on the host, e.g.:
//
//	ip addr add 192.0.2.2/32 dev eth0
//
// The responder also records observed UDP endpoints in NNCS_NAT_FILE so the
// nextendo-nex natbridge can hand joiners the host's real UDP port.

var nncsPorts = []int{10025, 10125}
var nncsSinkPorts = []int{33334, 33335}
var nncsLogCount atomic.Int64

type nncsServer struct {
	ip        net.IP
	ipU32     uint32
	primary   *net.UDPConn // :10025
	secondary *net.UDPConn // :10125
	alternate *net.UDPConn // ephemeral port, same IP
}

var nncsServers []*nncsServer

func startNNCS() {
	if os.Getenv("NNCS_ENABLE") == "0" {
		fmt.Println("[NNCS] disabled (NNCS_ENABLE=0)")
		return
	}
	bindEnv := envOr("NNCS_IPS", envOr("NNCS_SERVER_IP", nextendoHost))
	if strings.TrimSpace(bindEnv) == "" || strings.TrimSpace(bindEnv) == "0.0.0.0" {
		bindEnv = envOr("NNCS_SERVER_IP", nextendoHost)
	}
	if strings.TrimSpace(bindEnv) == "" {
		fmt.Println("[NNCS] no NNCS address configured (set NNCS_IPS or NNCS_SERVER_IP)")
		return
	}
	for _, ipStr := range strings.Split(bindEnv, ",") {
		ipStr = strings.TrimSpace(ipStr)
		if ipStr == "" {
			continue
		}
		ip := net.ParseIP(ipStr)
		if ip == nil {
			fmt.Printf("[NNCS] ignoring invalid NNCS_IPS address %q\n", ipStr)
			continue
		}
		s := &nncsServer{ip: ip, ipU32: ipv4ToU32(ip)}
		var err error
		s.primary, err = net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: 10025})
		if err != nil {
			fmt.Printf("[NNCS] cannot listen on %s:10025: %v\n", ipStr, err)
			continue
		}
		s.secondary, err = net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: 10125})
		if err != nil {
			fmt.Printf("[NNCS] cannot listen on %s:10125: %v\n", ipStr, err)
		}
		s.alternate, err = net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: 0})
		if err != nil {
			fmt.Printf("[NNCS] cannot listen on alternate socket on %s: %v\n", ipStr, err)
		}
		if s.primary != nil {
			fmt.Printf("[NNCS] NAT-check responder on UDP %s:10025\n", ipStr)
			go serveNNCS(s, s.primary, 10025)
		}
		if s.secondary != nil {
			fmt.Printf("[NNCS] NAT-check responder on UDP %s:10125\n", ipStr)
			go serveNNCS(s, s.secondary, 10125)
		}
		if s.alternate != nil {
			fmt.Printf("[NNCS] alternate reply socket on UDP %s:%d\n", ipStr, s.alternate.LocalAddr().(*net.UDPAddr).Port)
		}
		for _, port := range nncsSinkPorts {
			conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip, Port: port})
			if err != nil {
				fmt.Printf("[NNCS] cannot listen on sinkhole %s:%d: %v\n", ipStr, port, err)
				continue
			}
			fmt.Printf("[NNCS] sinkhole listener on UDP %s:%d\n", ipStr, port)
			go serveSink(conn, port)
		}
		nncsServers = append(nncsServers, s)
	}
	if len(nncsServers) < 2 {
		fmt.Println("[NNCS] warning: fewer than two NNCS addresses configured; Pia NAT classification needs two distinct IPs")
	}
}

func serveNNCS(s *nncsServer, conn *net.UDPConn, listenPort int) {
	buf := make([]byte, 128)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 16 {
			logNNCS("[NNCS] short packet %d bytes from %s on %s:%d\n", n, src, s.ip, listenPort)
			continue
		}
		typ := binary.BigEndian.Uint32(buf[0:4])
		recordNATEndpoint(src)

		out := conn
		outIP := s.ipU32
		switch typ {
		case 2:
			// Reply from a different IP and a different port: use the other
			// configured NNCS server's alternate socket.
			for _, other := range nncsServers {
				if !other.ip.Equal(s.ip) && other.alternate != nil {
					out = other.alternate
					outIP = other.ipU32
					break
				}
			}
		case 3, 102:
			// Same IP, different port.
			if s.alternate != nil {
				out = s.alternate
			}
		default:
			// Types 1, 4, 5, 101, 103 and unknown types: reply from the
			// receiving socket (regular IP and port).
		}

		reply := make([]byte, 16)
		copy(reply[0:4], buf[0:4])
		binary.BigEndian.PutUint32(reply[4:8], uint32(src.Port))
		binary.BigEndian.PutUint32(reply[8:12], ipv4ToU32(src.IP))
		binary.BigEndian.PutUint32(reply[12:16], outIP)
		if _, err := out.WriteToUDP(reply, src); err != nil {
			logNNCS("[NNCS] reply to %s failed: %v\n", src, err)
			continue
		}
		from := "?"
		if a, ok := out.LocalAddr().(*net.UDPAddr); ok {
			from = a.String()
		}
		logNNCS("[NNCS] recv %s:%d src=%s type=%d -> reply from %s %s\n", s.ip, listenPort, src, typ, from, hex.EncodeToString(reply))
	}
}

func serveSink(conn *net.UDPConn, port int) {
	buf := make([]byte, 256)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		logNNCS("[NNCS] sink=%d src=%s len=%d\n", port, src, n)
	}
}

var (
	natMu        sync.Mutex
	natEndpoints = map[string]int{}
)

func recordNATEndpoint(src *net.UDPAddr) {
	natMu.Lock()
	defer natMu.Unlock()
	ip := src.IP.String()
	if natEndpoints[ip] == src.Port {
		return
	}
	natEndpoints[ip] = src.Port
	path := envOr("NNCS_NAT_FILE", "/tmp/nat_endpoints.txt")
	var b strings.Builder
	for k, v := range natEndpoints {
		fmt.Fprintf(&b, "%s %d\n", k, v)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0644); err == nil {
		_ = os.Rename(tmp, path)
	}
	fmt.Printf("[NNCS] recorded UDP endpoint %s:%d -> %s\n", ip, src.Port, path)
}

func logNNCS(format string, args ...any) {
	if nncsLogCount.Add(1) <= 5000 {
		fmt.Printf(format, args...)
	}
}

func ipv4ToU32(ip net.IP) uint32 {
	if v4 := ip.To4(); v4 != nil {
		return binary.BigEndian.Uint32(v4)
	}
	return 0
}
