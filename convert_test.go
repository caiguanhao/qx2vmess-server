package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func decodeSubscription(t *testing.T, out []byte) string {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("output is not standard base64: %v", err)
	}
	return strings.TrimSpace(string(decoded))
}

func decodeNode(t *testing.T, link string) VmessNode {
	t.Helper()
	payload, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(link, "vmess://"))
	if err != nil {
		t.Fatalf("vmess link inner base64: %v", err)
	}
	var node VmessNode
	if err := json.Unmarshal(payload, &node); err != nil {
		t.Fatalf("vmess node JSON: %v", err)
	}
	return node
}

func TestParseQXLine(t *testing.T) {
	line := "vmess=node.example.com:443,method=chacha20-poly1305,password=11111111-1111-1111-1111-111111111111,fast-open=true,udp-relay=true,tag=Example Node,obfs=ws,obfs-uri=/,obfs-host=cdn.example.com"

	node, err := ParseQXLine(line)
	if err != nil {
		t.Fatalf("ParseQXLine: %v", err)
	}
	want := &VmessNode{
		V:    "2",
		Ps:   "Example Node",
		Add:  "node.example.com",
		Port: "443",
		ID:   "11111111-1111-1111-1111-111111111111",
		Aid:  "0",
		Net:  "ws",
		Type: "none",
		Host: "cdn.example.com",
		Path: "/",
	}
	if *node != *want {
		t.Errorf("ParseQXLine() = %+v, want %+v", *node, want)
	}
}

func TestParseQXLineCommaInTag(t *testing.T) {
	line := "vmess=example.org:8443,password=uuid,obfs=wss,obfs-uri=/ws,obfs-host=cdn.example.org,tag=Example,Node"
	node, err := ParseQXLine(line)
	if err != nil {
		t.Fatalf("ParseQXLine: %v", err)
	}
	if node.Ps != "Example,Node" {
		t.Errorf("Ps = %q, want Example,Node", node.Ps)
	}
	if node.Net != "ws" || node.TLS != "tls" {
		t.Errorf("obs wss mapping wrong: net=%q tls=%q", node.Net, node.TLS)
	}
}

func TestParseQXLineMissingPassword(t *testing.T) {
	if _, err := ParseQXLine("vmess=example.com:443,obfs=ws"); err == nil {
		t.Fatal("expected error for missing password")
	}
}

func TestConvertSubscriptionBase64QX(t *testing.T) {
	qx := strings.Join([]string{
		"vmess=node1.example.com:443,method=chacha20-poly1305,password=uuid-1,tag=Example Node,obfs=ws,obfs-uri=/,obfs-host=cdn.example.com",
		"vmess=node2.example.com:443,method=chacha20-poly1305,password=uuid-2,tag=Example Node 2,obfs=ws,obfs-uri=/,obfs-host=cdn.example.com",
	}, "\n")
	body := base64.StdEncoding.EncodeToString([]byte(qx))

	out, err := ConvertSubscription([]byte(body))
	if err != nil {
		t.Fatalf("ConvertSubscription: %v", err)
	}

	links := strings.Split(decodeSubscription(t, out), "\n")
	if len(links) != 2 {
		t.Fatalf("got %d vmess links, want 2", len(links))
	}

	for i, line := range links {
		if !strings.HasPrefix(line, "vmess://") {
			t.Fatalf("line %d does not start with vmess://: %q", i, line)
		}
		node := decodeNode(t, line)
		if node.ID != "uuid-1" && node.ID != "uuid-2" {
			t.Errorf("unexpected id %q", node.ID)
		}
		if node.Net != "ws" || node.Path != "/" || node.Host != "cdn.example.com" {
			t.Errorf("unexpected transport: %+v", node)
		}
	}
}

func TestConvertSubscriptionPlainTextQX(t *testing.T) {
	qx := "vmess=node.example.com:443,password=uuid-1,tag=test,obfs=ws,obfs-uri=/,obfs-host=cdn.example.com"
	out, err := ConvertSubscription([]byte(qx))
	if err != nil {
		t.Fatalf("ConvertSubscription: %v", err)
	}
	if !strings.HasPrefix(decodeSubscription(t, out), "vmess://") {
		t.Errorf("unexpected output: %q", out)
	}
}

func TestConvertSubscriptionPassthroughVmess(t *testing.T) {
	inner := base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"node","add":"example.com","port":"443","id":"uuid","aid":"0","net":"ws","type":"none","host":"h","path":"/","tls":""}`))
	link := "vmess://" + inner
	body := base64.StdEncoding.EncodeToString([]byte(link))

	out, err := ConvertSubscription([]byte(body))
	if err != nil {
		t.Fatalf("ConvertSubscription: %v", err)
	}
	if got := decodeSubscription(t, out); got != link {
		t.Errorf("passthrough mismatch:\n got %q\nwant %q", got, link)
	}
}

func TestConvertSubscriptionNoNodes(t *testing.T) {
	if _, err := ConvertSubscription([]byte("hysteria2://uuid@host:443")); err == nil {
		t.Fatal("expected error when no vmess nodes present")
	}
}
