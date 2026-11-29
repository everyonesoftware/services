// Test-only backend boundaries; HTTP routes, auth, cookies, logs, queue and JSON are the real server.
package main
import("io";"errors";"context";"fmt";"log";"net";"net/http";"os";"path/filepath";"time";"services/internal/auth";"services/internal/dashboard";"services/internal/dockerapi";"services/internal/groups";"services/internal/monitor")
type source struct{}
func(source)Containers()([]groups.Container,error){return []groups.Container{{ID:"native-container",Name:"web",Project:"native-fixture",Service:"web",Image:"ghcr.io/example/site:latest",State:"running",Health:"healthy",CurrentDigest:"sha256:old",ProposedDigest:"sha256:new",UpdateAvailable:true}},nil}
func(source)Logs(context.Context,string,dockerapi.LogOptions)([]dockerapi.LogRecord,error){return []dockerapi.LogRecord{{Timestamp:time.Now().Add(-time.Second).Truncate(time.Second),Stream:"stdout",Message:"native boundary evidence"}},nil}
func(source)Apply([]groups.Container){}
func(source)CheckNow(context.Context,[]groups.Container)error{return nil}
func(source)Pull(context.Context,groups.Container)error{return nil}
func(source)Update(context.Context,groups.Container)error{return nil}
func(source)UpdateProject(context.Context,[]groups.Container)error{return nil}
func main(){directory,err:=os.MkdirTemp(os.Getenv("TMPDIR"),"services-native-protocol-");if err!=nil{log.Fatal(err)};defer os.RemoveAll(directory);store,err:=auth.Open(filepath.Join(directory,"auth.db"));if err!=nil{log.Fatal(err)};defer store.Close();if _,err=store.Bootstrap("native-test","fixture-password-only");err!=nil{log.Fatal(err)};inventory:=source{};m:=monitor.New(inventory,nil);if err=m.Poll(context.Background());err!=nil{log.Fatal(err)};s:=dashboard.NewWithActions(m,inventory,inventory,1);s.SetActionSource(inventory);s.SetLogSource(inventory);if err=s.ConfigureAuthentication(store,"");err!=nil{log.Fatal(err)};listener,err:=net.Listen("tcp","127.0.0.1:0");if err!=nil{log.Fatal(err)};go func(){_,_=io.Copy(io.Discard,os.Stdin);_ = listener.Close()}();fmt.Printf("READY http://%s\n",listener.Addr());if err=http.Serve(listener,s);err!=nil&&!errors.Is(err,net.ErrClosed){log.Print(err)}}
