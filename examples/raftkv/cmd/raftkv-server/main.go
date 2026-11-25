// Command raftkv-server runs one node of the replicated kv store for real. It is the
// same raftkv.Node that raftkv-sim simulates, wired to real I/O.
//
//	raftkv-server -id 1 -cluster http://127.0.0.1:12379,http://127.0.0.1:22379,http://127.0.0.1:32379 -port 12380
//	curl -L http://127.0.0.1:12380/my-key -XPUT -d bar
//	curl -L http://127.0.0.1:22380/my-key
//
// Unlike raftexample, a PUT returns only after it commits, and a GET is
// linearizable (it goes through the raft log).
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"

	"github.com/prince776/go-dst-kit/examples/raftkv/server"
)

func main() {
	cluster := flag.String("cluster", "http://127.0.0.1:9021", "comma-separated peer URLs; node i is the i-th")
	id := flag.Uint64("id", 1, "node ID (1-based index into -cluster)")
	port := flag.Int("port", 9121, "client API port")
	dir := flag.String("data", "", "data directory (default raftkv-server-<id>)")
	flag.Parse()

	urls := strings.Split(*cluster, ",")
	peers := map[uint64]string{}
	for i, u := range urls {
		peers[uint64(i+1)] = u
	}
	if *dir == "" {
		*dir = fmt.Sprintf("raftkv-server-%d", *id)
	}
	s, err := server.NewServer(*id, peers, *dir, server.DefaultConfig())
	if err != nil {
		log.Fatal(err)
	}
	s.Start()

	self, err := url.Parse(peers[*id])
	if err != nil {
		log.Fatal(err)
	}
	h := s.Handler()
	go func() { log.Fatal(http.ListenAndServe(self.Host, h)) }()                 // peers
	go func() { log.Fatal(http.ListenAndServe(fmt.Sprintf(":%d", *port), h)) }() // clients
	log.Printf("raftkv-server node %d: peers on %s, clients on :%d, data in %s", *id, self.Host, *port, *dir)

	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	<-c
	s.Stop()
}
