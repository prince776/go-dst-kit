package devenv_test

import (
	"math/rand/v2"
	"testing"

	"github.com/prince776/go-dst-kit/internal/devenv"
	"github.com/prince776/go-dst-kit/internal/sched"
)

func draws(r *rand.Rand) [4]uint64 { return [4]uint64{r.Uint64(), r.Uint64(), r.Uint64(), r.Uint64()} }

// Verifies: [streams-namespaced]
// Fails if: two disks (on two machines, or a machine's root disk and a
// mount) or a disk and the network drawing from the same label share a
// stream, or one shares the runner's; or the built-in devices' streams
// aren't exactly the labels they drew from before (simdisk's
// "machine/NAME/disk", "@DIR" for a mount, and its "/holes", "/dirs",
// "/meta", "/corrupt"; simnet's "network", "network/udp-links",
// "net/link/A>B"), which would move every recorded seed's fingerprint.
func TestStreamsNamespaced(t *testing.T) {
	s := sched.New(sched.Options{Seed: 7})
	disk := func(host, label string) *devenv.Env {
		return devenv.NewEnv(s, nil, nil, host+"/disk", host, label, "config/"+label+"/", nil)
	}
	rootA, rootB := disk("a", "machine/a/disk"), disk("b", "machine/b/disk")
	walA := disk("a", "machine/a/disk@wal")
	network := devenv.NewEnv(s, nil, nil, "fabric", "", "network", "net/", nil)

	// Distinct: the same label, each device's own stream.
	run := map[string][4]uint64{
		"a's disk":  draws(rootA.Rand("x")),
		"b's disk":  draws(rootB.Rand("x")),
		"a's mount": draws(walA.Rand("x")),
		"network":   draws(network.Rand("x")),
		"runner":    draws(s.Rand("x")),
	}
	config := map[string][4]uint64{
		"a's disk":  draws(rootA.ConfigRand("x")),
		"b's disk":  draws(rootB.ConfigRand("x")),
		"a's mount": draws(walA.ConfigRand("x")),
		"network":   draws(network.ConfigRand("x")),
		"runner":    draws(s.ConfigRand("x")),
	}
	for kind, m := range map[string]map[string][4]uint64{"Rand": run, "ConfigRand": config} {
		seen := map[[4]uint64]string{}
		for who, d := range m {
			if other, ok := seen[d]; ok {
				t.Errorf("%s(\"x\"): %s and %s share a stream", kind, who, other)
			}
			seen[d] = who
		}
	}

	// Exact: the built-ins' streams are today's labels.
	same := []struct {
		name      string
		got, want *rand.Rand
	}{
		{"disk", rootA.Rand(""), s.Rand("machine/a/disk")},
		{"disk holes", rootA.Rand("holes"), s.Rand("machine/a/disk/holes")},
		{"disk dirs", rootB.Rand("dirs"), s.Rand("machine/b/disk/dirs")},
		{"disk meta", rootA.Rand("meta"), s.Rand("machine/a/disk/meta")},
		{"disk corrupt", rootA.Rand("corrupt"), s.Rand("machine/a/disk/corrupt")},
		{"mount", walA.Rand(""), s.Rand("machine/a/disk@wal")},
		{"mount holes", walA.Rand("holes"), s.Rand("machine/a/disk@wal/holes")},
		{"network", network.Rand(""), s.Rand("network")},
		{"udp links", network.Rand("udp-links"), s.Rand("network/udp-links")},
		{"link", network.ConfigRand("link/a>b"), s.ConfigRand("net/link/a>b")},
	}
	for _, c := range same {
		if g, w := draws(c.got), draws(c.want); g != w {
			t.Errorf("%s: the device's stream isn't the built-in's label (%x, want %x)", c.name, g, w)
		}
	}
}
