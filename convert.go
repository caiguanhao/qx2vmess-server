package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"unicode/utf8"
)

// DefaultUserAgent is the User-Agent that makes Quantumult X-aware
// subscription servers return the QX format (and, for some providers, a
// different set of entry domains).
const DefaultUserAgent = "Quantumult%20X/1.0"

// VmessNode is the JSON object encoded into a standard vmess:// link.
type VmessNode struct {
	V    string `json:"v"`
	Ps   string `json:"ps"`
	Add  string `json:"add"`
	Port string `json:"port"`
	ID   string `json:"id"`
	Aid  string `json:"aid"`
	Net  string `json:"net"`
	Type string `json:"type"`
	Host string `json:"host"`
	Path string `json:"path"`
	TLS  string `json:"tls"`
	SNI  string `json:"sni,omitempty"`
	Alpn string `json:"alpn,omitempty"`
}

// ParseQXLine parses one Quantumult X style vmess line:
//
//	vmess=host:port,method=...,password=...,tag=...,obfs=ws,obfs-uri=/,obfs-host=...
func ParseQXLine(line string) (*VmessNode, error) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "vmess=") {
		return nil, fmt.Errorf("invalid QX vmess line: must start with vmess=")
	}
	rest := strings.TrimPrefix(line, "vmess=")

	hostPort, paramPart, _ := strings.Cut(rest, ",")

	host, port, err := net.SplitHostPort(strings.TrimSpace(hostPort))
	if err != nil || host == "" || port == "" {
		return nil, fmt.Errorf("invalid host:port in QX vmess line: %q", hostPort)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return nil, fmt.Errorf("invalid port in QX vmess line: %q", port)
	}

	// Collect key=value pairs, tolerating commas inside a value (e.g. tag).
	kv := make(map[string]string, 8)
	lastKey := ""
	for part := range strings.SplitSeq(paramPart, ",") {
		if key, val, ok := strings.Cut(part, "="); ok {
			lastKey = strings.TrimSpace(key)
			kv[lastKey] = val
		} else if lastKey != "" {
			kv[lastKey] += "," + part
		}
	}

	node := &VmessNode{
		V:    "2",
		Ps:   kv["tag"],
		Add:  host,
		Port: port,
		ID:   kv["password"],
		Aid:  "0",
		Net:  "tcp",
		Type: "none",
		Host: kv["obfs-host"],
		Path: kv["obfs-uri"],
	}
	if node.ID == "" {
		return nil, errors.New("invalid QX vmess line: missing password")
	}

	switch obfs := strings.ToLower(kv["obfs"]); obfs {
	case "wss":
		node.Net, node.TLS = "ws", "tls"
	case "ws":
		node.Net = "ws"
	case "tls":
		node.TLS = "tls"
	case "", "tcp":
	default:
		node.Net = obfs
	}

	if v := kv["tls"]; v == "1" || strings.EqualFold(v, "true") {
		node.TLS = "tls"
	}
	node.SNI = kv["sni"]
	if node.SNI == "" {
		node.SNI = kv["tls-host"]
	}
	node.Alpn = kv["alpn"]

	return node, nil
}

var base64Encodings = []*base64.Encoding{
	base64.StdEncoding,
	base64.RawStdEncoding,
	base64.URLEncoding,
	base64.RawURLEncoding,
}

func decodeBase64(s string) ([]byte, error) {
	compact := strings.Join(strings.Fields(s), "")
	var lastErr error
	for _, enc := range base64Encodings {
		b, err := enc.DecodeString(compact)
		if err == nil {
			return b, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// ConvertSubscription converts a Quantumult X subscription into the standard
// V2RayN subscription format: base64-encoded list of vmess:// URIs.
//
// The input may be base64-encoded (as served by subscription providers) or
// plain text. Lines already using the standard vmess:// format are passed
// through unchanged.
func ConvertSubscription(body []byte) ([]byte, error) {
	src := strings.TrimSpace(string(body))

	if decoded, err := decodeBase64(src); err == nil && utf8.Valid(decoded) {
		src = string(decoded)
	}

	var links []string
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	for line := range strings.SplitSeq(src, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "vmess="):
			node, err := ParseQXLine(line)
			if err != nil {
				continue
			}
			buf.Reset()
			if err := enc.Encode(node); err != nil {
				return nil, err
			}
			payload := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
			links = append(links, "vmess://"+base64.StdEncoding.EncodeToString(payload))
		case strings.HasPrefix(line, "vmess://"):
			links = append(links, line)
		}
	}

	if len(links) == 0 {
		return nil, errors.New("no vmess nodes found in subscription")
	}

	out := base64.StdEncoding.EncodeToString([]byte(strings.Join(links, "\n")))
	return []byte(out), nil
}
