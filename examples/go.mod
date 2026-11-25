module github.com/prince776/go-dst-kit/examples

go 1.26

toolchain go1.26.11

require (
	github.com/prince776/go-dst-kit v0.0.0
	go.etcd.io/raft/v3 v3.7.0
	google.golang.org/protobuf v1.36.11
)

replace (
	// The library, from this repository.
	github.com/prince776/go-dst-kit => ../
	// etcd raft v3.7.0 with one determinism patch (injectable Config.Rand).
	// See third_party/raft-determinism.patch.
	go.etcd.io/raft/v3 => ./third_party/raft
)
