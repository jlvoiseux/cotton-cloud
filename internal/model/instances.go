package model

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Sizes of EC2 instance types, RDS/DocumentDB instance classes and
// ElastiCache node types. Cotton Cloud runs every machine as a container
// capped at a fraction of its AWS memory (MemoryScale): a whole platform
// must fit on one Mac next to engine builds. CPU is a quota, not a
// reservation, so vCPUs are kept as AWS sizes them (bounded by the VM's).

// Resources is what one machine gets.
type Resources struct {
	MemoryBytes int64
	VCPUs       float64
}

func (r Resources) String() string {
	return fmt.Sprintf("%s, %g vCPU", FormatBytes(r.MemoryBytes), r.VCPUs)
}

const (
	MiB = int64(1) << 20
	GiB = int64(1) << 30
)

// DefaultMemoryScale is the share of an instance's AWS memory a Cotton
// Cloud container gets.
const DefaultMemoryScale = 0.5

// TagMemory, on a node group or a database, is a memory cap ("6Gi",
// "512Mi") replacing the scaled AWS size.
const TagMemory = "cotton.cloud/memory"

// sizeVCPUs is the vCPU count of the general-purpose families by size.
var sizeVCPUs = map[string]float64{
	"medium": 1, "large": 2, "xlarge": 4, "2xlarge": 8, "4xlarge": 16,
	"8xlarge": 32, "12xlarge": 48, "16xlarge": 64, "24xlarge": 96,
}

// burstable are the t families, which have their own table: size ->
// (vCPUs, GiB).
var burstable = map[string][2]float64{
	"nano": {2, 0.5}, "micro": {2, 1}, "small": {2, 2}, "medium": {2, 4},
	"large": {2, 8}, "xlarge": {4, 16}, "2xlarge": {8, 32},
}

// memPerVCPU is GiB per vCPU by family letter: compute, general, memory.
var memPerVCPU = map[byte]float64{'c': 2, 'm': 4, 'r': 8}

// InstanceType returns the AWS size of an EC2 instance type (m7g.xlarge:
// 16 GiB, 4 vCPU). Families c, m, r and t of every generation are known.
func InstanceType(name string) (Resources, error) {
	family, size, ok := strings.Cut(name, ".")
	if !ok || family == "" {
		return Resources{}, fmt.Errorf("unknown instance type %q", name)
	}
	if family[0] == 't' {
		if s, ok := burstable[size]; ok {
			return Resources{MemoryBytes: int64(s[1] * float64(GiB)), VCPUs: s[0]}, nil
		}
		return Resources{}, fmt.Errorf("unknown instance type %q", name)
	}
	per, ok := memPerVCPU[family[0]]
	vcpus, ok2 := sizeVCPUs[size]
	if !ok || !ok2 || len(family) < 2 || family[1] < '1' || family[1] > '9' {
		return Resources{}, fmt.Errorf("unknown instance type %q (Cotton Cloud knows the c, m, r and t families)", name)
	}
	return Resources{MemoryBytes: int64(per * vcpus * float64(GiB)), VCPUs: vcpus}, nil
}

// cacheNodes are ElastiCache node types whose memory is not a round
// number: GiB.
var cacheNodes = map[string]float64{
	"micro": 0.5, "small": 1.37, "medium": 3.09,
}

// DBClass returns the AWS size of an RDS or DocumentDB instance class
// (db.t4g.micro) or an ElastiCache node type (cache.t4g.micro).
func DBClass(class string) (Resources, error) {
	switch {
	case strings.HasPrefix(class, "db."):
		if class == "db.serverless" {
			return Resources{MemoryBytes: 2 * GiB, VCPUs: 1}, nil
		}
		return InstanceType(strings.TrimPrefix(class, "db."))
	case strings.HasPrefix(class, "cache."):
		t := strings.TrimPrefix(class, "cache.")
		family, size, _ := strings.Cut(t, ".")
		if strings.HasPrefix(family, "t") {
			if gib, ok := cacheNodes[size]; ok {
				return Resources{MemoryBytes: int64(gib * float64(GiB)), VCPUs: 2}, nil
			}
		}
		return InstanceType(t)
	}
	return Resources{}, fmt.Errorf("unknown instance class %q", class)
}

// Scaled is the local size of a machine of AWS size r: its memory scaled
// and rounded to 64 MiB, at least 128 MiB, unless TagMemory overrides it;
// its vCPUs at most maxCPUs (the VM's) when that is known.
func Scaled(r Resources, scale float64, tags map[string]string, maxCPUs float64) (Resources, error) {
	if scale <= 0 {
		scale = DefaultMemoryScale
	}
	mem := int64(float64(r.MemoryBytes) * scale)
	mem = max(128*MiB, mem/(64*MiB)*(64*MiB))
	out := Resources{MemoryBytes: mem, VCPUs: r.VCPUs}
	b, err := parseMemoryTag(tags)
	if err != nil {
		return out, err
	}
	if b > 0 {
		out.MemoryBytes = b
	}
	if maxCPUs > 0 && out.VCPUs > maxCPUs {
		out.VCPUs = maxCPUs
	}
	return out, nil
}

// CheckMemoryTag reports a TagMemory that is not a size.
func CheckMemoryTag(tags map[string]string) error {
	_, err := parseMemoryTag(tags)
	return err
}

// parseMemoryTag reads TagMemory: 0 when absent.
func parseMemoryTag(tags map[string]string) (int64, error) {
	v, ok := tags[TagMemory]
	if !ok {
		return 0, nil
	}
	b, err := ParseBytes(v)
	if err != nil || b < 64*MiB {
		return 0, fmt.Errorf("tag %s: want a size such as 512Mi or 6Gi, got %q", TagMemory, v)
	}
	return b, nil
}

// ParseBytes reads a Kubernetes-style size: 512Mi, 6Gi, 1.5G, 1024.
func ParseBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	units := []struct {
		suffix string
		mult   float64
	}{
		{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"Gi", 1 << 30}, {"Ti", 1 << 40},
		{"k", 1e3}, {"K", 1e3}, {"M", 1e6}, {"G", 1e9}, {"T", 1e12},
	}
	mult := 1.0
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			s, mult = strings.TrimSuffix(s, u.suffix), u.mult
			break
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || math.IsInf(f, 0) {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	return int64(f * mult), nil
}

// FormatBytes prints a size in binary units: 512 MiB, 6 GiB, 1.5 GiB.
func FormatBytes(b int64) string {
	switch {
	case b >= GiB:
		g := math.Round(float64(b)/float64(GiB)*100) / 100
		return strconv.FormatFloat(g, 'f', -1, 64) + " GiB"
	case b >= MiB:
		return strconv.FormatInt(b/MiB, 10) + " MiB"
	}
	return strconv.FormatInt(b, 10) + " B"
}

// NodeArch is the architecture of every node: the Mac's. Nodes never run
// under emulation.
const NodeArch = "arm64"

// CheckAMIType accepts the arm64 Linux AMI types (Graviton): every node is
// an arm64 k3s container, and x86_64 nodes would run under emulation.
func CheckAMIType(amiType string) error {
	switch {
	case amiType == "":
		return nil
	case strings.HasPrefix(amiType, "WINDOWS"), amiType == "CUSTOM":
		return fmt.Errorf("AMI type %s is not served (use an ARM_64 Linux type)", amiType)
	case strings.Contains(amiType, "ARM_64"):
		return nil
	}
	return fmt.Errorf("AMI type %s is not served: nodes are arm64 only (use an ARM_64 type, e.g. %s)", amiType, DefaultAMIType)
}

// DefaultAMIType is reported for node groups created without one.
const DefaultAMIType = "AL2023_ARM_64_STANDARD"
