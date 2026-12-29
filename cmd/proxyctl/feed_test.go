package main

import (
 "encoding/base64"
 "testing"
 "github.com/qichendev/proxyctl/internal/manager"
)

func TestFeeds(t *testing.T){
 uri:="trojan://fake@example.org:443#美国"
 for _,s:=range []string{uri,base64.StdEncoding.EncodeToString([]byte(uri)),"proxies:\n - {name: 美国, type: trojan, server: example.org, port: 443, password: fake}","{\"outbounds\":[{\"tag\":\"美国\",\"type\":\"trojan\",\"server\":\"example.org\",\"server_port\":443,\"password\":\"fake\"}]}"}{
  n:=parseFeed([]byte(s))
  if len(n)!=1 || n[0]["tag"]!="美国" || n[0]["password"]!="fake"{t.Fatal("conversion failed")}
 }
 if usable(nil,"剩余流量：123") || usable(nil,"📢大陆加速") || usable(manager.Outbound{"tls":map[string]string{"certificate_path":"/tmp/test"}},"bad"){t.Fatal("unsafe entry")}
 c:=manager.DefaultConfig()
 c.Outbounds=append(c.Outbounds,manager.Outbound{"tag":"x"})
 for _,q:=range []string{"1","美国01 Hyper","x"}{
  if tag,e:=resolve(c,map[string]string{"x":"🇺🇸 美国01 Hyper"},q);e!=nil || tag!="x"{t.Fatal(q)}
 }
}
