//dst:simulated
package realio

import (
	"archive/zip"
	"crypto/tls"
	"database/sql"
	"debug/buildinfo"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"debug/plan9obj"
	"fmt"
	htmpl "html/template"
	"log/syslog"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/cookiejar"
	"net/http/fcgi"
	"net/rpc"
	"net/rpc/jsonrpc"
	"net/smtp"
	"net/textproto"
	"os"
	"os/exec"
	"os/user"
	"plugin"
	"syscall"
	ttmpl "text/template"
)

func listed() {
	_ = tls.Dial                     // want `crypto/tls.Dial .*\[escape\]`
	_ = tls.DialWithDialer           // want `crypto/tls.DialWithDialer .*\[escape\]`
	var _ tls.Dialer                 // want `crypto/tls.Dialer escapes the World.*\[escape\]`
	_ = tls.Listen                   // want `crypto/tls.Listen .*\[escape\]`
	_ = tls.LoadX509KeyPair          // want `crypto/tls.LoadX509KeyPair .*\[escape\]`
	_ = smtp.Dial                    // want `net/smtp.Dial .*\[escape\]`
	_ = smtp.SendMail                // want `net/smtp.SendMail .*\[escape\]`
	_ = textproto.Dial               // want `net/textproto.Dial .*\[escape\]`
	_ = rpc.Dial                     // want `net/rpc.Dial .*\[escape\]`
	_ = rpc.DialHTTP                 // want `net/rpc.DialHTTP .*\[escape\]`
	_ = rpc.DialHTTPPath             // want `net/rpc.DialHTTPPath .*\[escape\]`
	_ = rpc.NewClient                // want `net/rpc.NewClient .*\[escape\]`
	_ = rpc.NewClientWithCodec       // want `net/rpc.NewClientWithCodec .*\[escape\]`
	_ = rpc.ServeConn                // want `net/rpc.ServeConn .*\[escape\]`
	_ = rpc.ServeCodec               // want `net/rpc.ServeCodec .*\[escape\]`
	_ = rpc.Accept                   // want `net/rpc.Accept .*\[escape\]`
	_ = (*rpc.Server).Accept         // want `net/rpc.Server.Accept .*\[escape\]`
	_ = (*rpc.Server).ServeConn      // want `net/rpc.Server.ServeConn .*\[escape\]`
	_ = (*rpc.Server).ServeCodec     // want `net/rpc.Server.ServeCodec .*\[escape\]`
	_ = (*rpc.Server).ServeHTTP      // want `net/rpc.Server.ServeHTTP .*\[escape\]`
	_ = jsonrpc.Dial                 // want `net/rpc/jsonrpc.Dial .*\[escape\]`
	_ = jsonrpc.NewClient            // want `net/rpc/jsonrpc.NewClient .*\[escape\]`
	_ = jsonrpc.ServeConn            // want `net/rpc/jsonrpc.ServeConn .*\[escape\]`
	_ = syslog.Dial                  // want `log/syslog.Dial .*\[escape\]`
	_ = syslog.New                   // want `log/syslog.New .*\[escape\]`
	_ = syslog.NewLogger             // want `log/syslog.NewLogger .*\[escape\]`
	_ = net.Interfaces               // want `net.Interfaces .*\[escape\]`
	_ = net.InterfaceAddrs           // want `net.InterfaceAddrs .*\[escape\]`
	_ = net.InterfaceByName          // want `net.InterfaceByName .*\[escape\]`
	_ = net.InterfaceByIndex         // want `net.InterfaceByIndex .*\[escape\]`
	_ = http.ServeFile               // want `net/http.ServeFile .*\[escape\]`
	var _ http.Dir                   // want `net/http.Dir escapes the World.*\[escape\]`
	var _ cgi.Handler                // want `net/http/cgi.Handler escapes the World.*\[escape\]`
	_ = cgi.Serve                    // want `net/http/cgi.Serve .*\[escape\]`
	_ = fcgi.Serve                   // want `net/http/fcgi.Serve .*\[escape\]`
	_ = cookiejar.New                // want `net/http/cookiejar.New .*\[real-clock\]`
	_ = sql.Open                     // want `database/sql.Open .*\[escape\]`
	_ = sql.OpenDB                   // want `database/sql.OpenDB .*\[escape\]`
	_ = zip.OpenReader               // want `archive/zip.OpenReader .*\[escape\]`
	_ = ttmpl.ParseFiles             // want `text/template.ParseFiles .*\[escape\]`
	_ = ttmpl.ParseGlob              // want `text/template.ParseGlob .*\[escape\]`
	_ = (*ttmpl.Template).ParseFiles // want `text/template.Template.ParseFiles .*\[escape\]`
	_ = (*ttmpl.Template).ParseGlob  // want `text/template.Template.ParseGlob .*\[escape\]`
	_ = htmpl.ParseFiles             // want `html/template.ParseFiles .*\[escape\]`
	_ = htmpl.ParseGlob              // want `html/template.ParseGlob .*\[escape\]`
	_ = (*htmpl.Template).ParseFiles // want `html/template.Template.ParseFiles .*\[escape\]`
	_ = (*htmpl.Template).ParseGlob  // want `html/template.Template.ParseGlob .*\[escape\]`
	_ = elf.Open                     // want `debug/elf.Open .*\[escape\]`
	_ = macho.Open                   // want `debug/macho.Open .*\[escape\]`
	_ = macho.OpenFat                // want `debug/macho.OpenFat .*\[escape\]`
	_ = pe.Open                      // want `debug/pe.Open .*\[escape\]`
	_ = plan9obj.Open                // want `debug/plan9obj.Open .*\[escape\]`
	_ = buildinfo.ReadFile           // want `debug/buildinfo.ReadFile .*\[escape\]`
	_ = plugin.Open                  // want `plugin.Open .*\[escape\]`
	_ = os.StartProcess              // want `os.StartProcess .*\[escape\]`
	_ = os.FindProcess               // want `os.FindProcess .*\[escape\]`
	_ = exec.LookPath                // want `os/exec.LookPath .*\[escape\]`
	_ = os.Stdin                     // want `os.Stdin .*\[escape\]`
	_ = fmt.Scan                     // want `fmt.Scan .*\[escape\]`
	_ = fmt.Scanf                    // want `fmt.Scanf .*\[escape\]`
	_ = fmt.Scanln                   // want `fmt.Scanln .*\[escape\]`
	_ = user.Current                 // want `os/user.Current .*\[escape\]`
	_ = user.Lookup                  // want `os/user.Lookup .*\[escape\]`
	_ = user.LookupId                // want `os/user.LookupId .*\[escape\]`
	_ = user.LookupGroup             // want `os/user.LookupGroup .*\[escape\]`
	_ = user.LookupGroupId           // want `os/user.LookupGroupId .*\[escape\]`
	_ = syscall.Open                 // want `syscall.Open .*\[escape\]`
	_ = syscall.Read                 // want `syscall.Read .*\[escape\]`
	_ = syscall.Write                // want `syscall.Write .*\[escape\]`
	_ = syscall.Pread                // want `syscall.Pread .*\[escape\]`
	_ = syscall.Pwrite               // want `syscall.Pwrite .*\[escape\]`
	_ = syscall.Close                // want `syscall.Close .*\[escape\]`
	_ = syscall.Fsync                // want `syscall.Fsync .*\[escape\]`
	_ = syscall.Ftruncate            // want `syscall.Ftruncate .*\[escape\]`
	_ = syscall.Unlink               // want `syscall.Unlink .*\[escape\]`
	_ = syscall.Rename               // want `syscall.Rename .*\[escape\]`
	_ = syscall.Mkdir                // want `syscall.Mkdir .*\[escape\]`
	_ = syscall.Rmdir                // want `syscall.Rmdir .*\[escape\]`
	_ = syscall.Chmod                // want `syscall.Chmod .*\[escape\]`
	_ = syscall.Chown                // want `syscall.Chown .*\[escape\]`
	_ = syscall.Symlink              // want `syscall.Symlink .*\[escape\]`
	_ = syscall.Readlink             // want `syscall.Readlink .*\[escape\]`
	_ = syscall.Stat                 // want `syscall.Stat .*\[escape\]`
	_ = syscall.Lstat                // want `syscall.Lstat .*\[escape\]`
	_ = syscall.Socket               // want `syscall.Socket .*\[escape\]`
	_ = syscall.Connect              // want `syscall.Connect .*\[escape\]`
	_ = syscall.Bind                 // want `syscall.Bind .*\[escape\]`
	_ = syscall.Listen               // want `syscall.Listen .*\[escape\]`
	_ = syscall.Accept               // want `syscall.Accept .*\[escape\]`
	_ = syscall.Sendto               // want `syscall.Sendto .*\[escape\]`
	_ = syscall.Recvfrom             // want `syscall.Recvfrom .*\[escape\]`
	_ = syscall.Exec                 // want `syscall.Exec .*\[escape\]`
	_ = syscall.ForkExec             // want `syscall.ForkExec .*\[escape\]`
	_ = syscall.StartProcess         // want `syscall.StartProcess .*\[escape\]`
	_ = syscall.Kill                 // want `syscall.Kill .*\[escape\]`
	_ = syscall.Pipe                 // want `syscall.Pipe .*\[escape\]`
	_ = syscall.Syscall              // want `syscall.Syscall .*\[escape\]`
	_ = syscall.Syscall6             // want `syscall.Syscall6 .*\[escape\]`
	_ = syscall.RawSyscall           // want `syscall.RawSyscall .*\[escape\]`
	_ = syscall.RawSyscall6          // want `syscall.RawSyscall6 .*\[escape\]`
	_ = syscall.Gettimeofday         // want `syscall.Gettimeofday .*\[escape\]`
	_ = syscall.Getenv               // want `syscall.Getenv .*\[escape\]`
	_ = syscall.Setenv               // want `syscall.Setenv .*\[escape\]`
	_ = syscall.Getpid               // want `syscall.Getpid .*\[escape\]`
	_ = syscall.Getppid              // want `syscall.Getppid .*\[escape\]`
	_ = syscall.Exit                 // want `syscall.Exit .*\[escape\]`
}

// A Use that says there is nothing is not prefixed with "use".
func wording() {
	_ = os.Chown // want `os.Chown escapes the World; nothing in the World stands for it`
}
