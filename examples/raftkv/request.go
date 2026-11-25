package raftkv

import "encoding/json"

type Op uint8

const (
	OpPut Op = iota + 1
	OpGet
)

// Request is a client operation. (Client, Seq) identifies it, so the node
// that proposed it can recognise it when it comes out of the raft log.
//
// raftexample proposed gob-encoded {Key, Val} strings and had no request
// identity, so it could never tell a client "your write committed". That is
// why its HTTP PUT replied 204 before anything was replicated.
type Request struct {
	Client uint64 `json:"c"`
	Seq    uint64 `json:"s"`
	Op     Op     `json:"o"`
	Key    string `json:"k"`
	Value  string `json:"v,omitempty"`
}

type Response struct {
	Client uint64
	Seq    uint64
	OK     bool   // the operation definitely took effect (or read was served)
	Value  string // for gets
	Found  bool   // for gets
	Err    string // definite failure: the operation did not happen
}

// encoding/json is deterministic for structs (field order) and sorts map
// keys. Encodings whose output varies between runs, such as gob with maps or
// protobuf text format (which adds random spaces on purpose), must never feed
// anything the simulator hashes or compares.
func encodeRequest(r Request) []byte {
	b, err := json.Marshal(r)
	if err != nil {
		panic(err)
	}
	return b
}

func decodeRequest(b []byte) (Request, error) {
	var r Request
	err := json.Unmarshal(b, &r)
	return r, err
}
