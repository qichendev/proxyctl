package manager

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefault(t *testing.T) {
	c:=DefaultConfig()
	if c.Route["final"]!="direct" || c.Inbounds[0]["listen"]!="127.0.0.1" {t.Fatal("unsafe defaults")}
	b,err:=Encode(c); if err!=nil {t.Fatal(err)}
	var parsed Config
	if err=decode(b,&parsed); err!=nil {t.Fatal(err)}
	if _,err=Normalize(parsed); err!=nil {t.Fatal(err)}
}

func TestImport(t *testing.T) {
	nodes,err:=ParseNodes([]byte(`{"inbounds":[{"type":"tun"}],"outbounds":[{"type":"direct","tag":"direct"},{"type":"socks","tag":"example","server":"127.0.0.1","server_port":1080}]}`))
	if err!=nil || len(nodes)!=1 {t.Fatalf("import: %v %v",nodes,err)}
	c:=DefaultConfig(); c.Outbounds=append(c.Outbounds,nodes...); c.Route["final"]="example"
	got,err:=Normalize(c); if err!=nil {t.Fatal(err)}
	if len(got.Inbounds)!=1 || got.Inbounds[0]["type"]!="mixed" || got.Route["final"]!="example" {t.Fatal("incorrect generated config")}
	if _,ok:=got.Outbounds[1]["server_port"].(json.Number); !ok {t.Fatal("number lost")}
}

func TestInvalidNodes(t *testing.T) {
	cases:=[]string{
		`[{"type":"socks","tag":"direct","server":"x","server_port":1}]`,
		`[{"type":"socks","tag":"a","server":"x","server_port":1},{"type":"socks","tag":"a","server":"x","server_port":1}]`,
		`{"type":"socks","tag":"bad tag","server":"x","server_port":1}`,
		`{"type":"tun","tag":"test"}`,
		`{"type":"socks","tag":"x","server":"x"}`,
		`{"type":"socks","tag":"x","server":"x","server_port":1} {}`,
	}
	for i,s:=range cases { if _,err:=ParseNodes([]byte(s)); err==nil {t.Errorf("accepted case %d",i)} }
	c:=DefaultConfig(); c.Route["final"]="missing"
	if _,err:=Normalize(c);err==nil{t.Fatal("accepted missing node")}
}

func TestLimitedAndStage(t *testing.T) {
	if _,err:=ReadLimited(strings.NewReader(strings.Repeat("x",MaxConfigBytes+1)));err==nil{t.Fatal("accepted oversized input")}
	path:=filepath.Join(t.TempDir(),"config.json")
	file,err:=Stage(path,[]byte("example"));if err!=nil{t.Fatal(err)}
	defer os.Remove(file)
	st,err:=os.Stat(file);if err!=nil{t.Fatal(err)}
	if st.Mode().Perm()!=0600{t.Fatal("insecure file permission")}
	b,err:=os.ReadFile(file);if err!=nil || !bytes.Equal(b,[]byte("example")){t.Fatal("incorrect staged data")}
}
