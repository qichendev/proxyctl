package main

import (
 "encoding/base64"
 "encoding/json"
 "fmt"
 "net/url"
 "strconv"
 "strings"
 "unicode"

 "github.com/qichendev/proxyctl/internal/manager"
 "gopkg.in/yaml.v3"
)

func str(x any) string { s,_:=x.(string);return s }

func usable(n manager.Outbound,name string)bool{
 if name=="" || len(name)>256 || strings.IndexFunc(name,unicode.IsControl)>=0 || strings.Contains(name,"://"){return false}
 for _,word:=range strings.Fields("剩余流量 套餐到期 到期时间 流量重置 距离下次 官网 过期时间 订阅更新 大陆加速 📢"){
  if strings.Contains(name,word){return false}
 }
 b,e:=json.Marshal(n)
 if e!=nil{return false}
 for _,key:=range []string{"_path\"","\"detour\"","\"bind_interface\"","\"routing_mark\"","\"network_namespace\"","\"plugin\"","\"plugin_opts\"","\"domain_resolver\""}{
  if strings.Contains(string(b),key){return false}
 }
 return true
}

func decode64(s string) string{
 s=strings.Join(strings.Fields(s),"")
 s=strings.NewReplacer("-","+","_","/").Replace(strings.TrimRight(s,"="))
 b,e:=base64.RawStdEncoding.DecodeString(s)
 if e!=nil{return ""}
 return string(b)
}

func parseFeed(b []byte) []manager.Outbound {
 s:=strings.TrimSpace(strings.TrimPrefix(string(b),"\ufeff"))
 if decoded:=decode64(s);strings.Contains(decoded,"://"){s=decoded}
 var nodes []manager.Outbound
 if strings.HasPrefix(s,"[") && json.Unmarshal([]byte(s),&nodes)==nil{return nodes}
 if strings.HasPrefix(s,"{"){
  var doc struct{Outbounds []manager.Outbound}
  if json.Unmarshal([]byte(s),&doc)==nil && doc.Outbounds!=nil{return doc.Outbounds}
 }
 var clash struct{Proxies []map[string]any}
 if yaml.Unmarshal([]byte(s),&clash)==nil && len(clash.Proxies)>0{
  for _,p:=range clash.Proxies {nodes=append(nodes,convert(p))}
  return nodes
 }
 for _,line:=range strings.Split(s,"\n"){
  if n:=link(strings.TrimSpace(line));n!=nil{nodes=append(nodes,n)}
 }
 return nodes
}

func integer(v any)int {i,_:=strconv.Atoi(fmt.Sprint(v));return i}

func convert(p map[string]any)manager.Outbound{
 typ:=str(p["type"])
 switch typ {case "ss":typ="shadowsocks";case "socks5":typ="socks";case "hy2":typ="hysteria2"}
 n:=manager.Outbound{"type":typ,"server":p["server"],"server_port":integer(p["port"]),"tag":p["name"]}
 if integer(p["port"])<1 || integer(p["port"])>65535 || p["plugin"]!=nil{return nil}
 for _,k:=range []string{"username","password","uuid","flow"} {if v:=str(p[k]);v!=""{n[k]=v}}
 if typ=="shadowsocks"{n["method"]=p["cipher"]}
 if typ=="vmess"{
  cipher:=str(p["cipher"]);if cipher==""{cipher="auto"}
  n["security"]=cipher
  n["alter_id"]=integer(p["alterId"])
 }
 if p["tls"]==true || typ=="trojan" || typ=="tuic" || typ=="hysteria2"{
  tls:=map[string]any{"enabled":true}
  for _,k:=range []string{"servername","sni"}{if s:=str(p[k]);s!=""{tls["server_name"]=s}}
  if fp:=str(p["client-fingerprint"]);fp!=""{tls["utls"]=map[string]any{"enabled":true,"fingerprint":fp}}
  if r,ok:=p["reality-opts"].(map[string]any);ok{
   tls["reality"]=map[string]any{"enabled":true,"public_key":r["public-key"],"short_id":str(r["short-id"])}
   if tls["utls"]==nil{tls["utls"]=map[string]any{"enabled":true,"fingerprint":"chrome"}}
  }
  n["tls"]=tls
 }
 switch str(p["network"]){
 case "","tcp":
 case "ws":
  opts,_:=p["ws-opts"].(map[string]any)
  t:=map[string]any{"type":"ws","path":str(opts["path"])}
  if opts["headers"]!=nil{t["headers"]=opts["headers"]}
  n["transport"]=t
 case "grpc":
  opts,_:=p["grpc-opts"].(map[string]any)
  n["transport"]=map[string]any{"type":"grpc","service_name":str(opts["grpc-service-name"])}
 default:return nil
 }
 return n
}

func link(s string) manager.Outbound {
 if strings.HasPrefix(s,"vmess://"){
  var v map[string]any
  if json.Unmarshal([]byte(decode64(s[8:])),&v)!=nil{return nil}
  return convert(map[string]any{"type":"vmess","name":v["ps"],"uuid":v["id"],"port":v["port"],"server":v["add"],"alterId":v["aid"],"cipher":v["scy"],"tls":v["tls"]=="tls","sni":v["sni"],"network":v["net"],"ws-opts":map[string]any{"path":v["path"],"headers":map[string]string{"Host":str(v["host"])}}})
 }
 if strings.HasPrefix(s,"ss://"){
  base,frag,_:=strings.Cut(s[5:],"#")
  if !strings.Contains(base,"@"){s="ss://"+decode64(base)+"#"+frag}
 }
 u,e:=url.Parse(s)
 if e!=nil || u.User==nil{return nil}
 q:=u.Query()
 name:=u.Fragment
 if name==""{name=u.Host}
 p:=map[string]any{"type":u.Scheme,"name":name,"server":u.Hostname(),"port":u.Port(),"network":q.Get("type"),"flow":q.Get("flow"),"sni":q.Get("sni"),"client-fingerprint":q.Get("fp")}
 switch u.Scheme {
 case "ss":
  if q.Has("plugin"){return nil}
  user,pass:=u.User.Username(),""
  var ok bool
  if pass,ok=u.User.Password();!ok{user,pass,ok=strings.Cut(decode64(user),":");if !ok{return nil}}
  p["cipher"],p["password"]=user,pass
 case "vless":p["uuid"]=u.User.Username()
 case "trojan","hy2","hysteria2":p["password"]=u.User.Username()
 case "tuic":p["uuid"]=u.User.Username();p["password"],_=u.User.Password()
 default:return nil
 }
 switch q.Get("security"){
 case "reality":p["reality-opts"]=map[string]any{"public-key":q.Get("pbk"),"short-id":q.Get("sid")};fallthrough
 case "tls":p["tls"]=true
 case "","none":
 default:return nil
 }
 opts:=map[string]any{"path":q.Get("path")}
 if host:=q.Get("host");host!=""{opts["headers"]=map[string]string{"Host":host}}
 p["ws-opts"]=opts
 p["grpc-opts"]=map[string]any{"grpc-service-name":q.Get("serviceName")}
 return convert(p)
}
