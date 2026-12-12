// Package catalog knows instance sizes on both sides: what an AWS instance
// class gives you in vCPU and memory, and which STACKIT machine type comes
// closest.
//
// STACKIT names machine types <family><generation>.<vCPU>, where the family is
// the CPU to RAM ratio: s 1:1, c 1:2, g 1:4, m 1:8, b 1:16. The table below
// is the Intel Gen3 line from the STACKIT docs (machine types, EU01). The
// list changes; `stackit server machine-type list` shows what a project can
// use today.
package catalog

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// MachineType is a STACKIT compute flavor.
type MachineType struct {
	Name  string
	VCPU  int
	RAMGB float64
}

// Ratio is GB of RAM per vCPU.
func (m MachineType) Ratio() float64 { return m.RAMGB / float64(m.VCPU) }

// stackitTypes is the Intel Gen3 line with CPU overprovisioning.
var stackitTypes = []MachineType{
	{"t3i.1", 1, 1},
	{"s3i.2", 2, 2}, {"s3i.4", 4, 4}, {"s3i.8", 8, 8}, {"s3i.16", 16, 16}, {"s3i.28", 28, 28}, {"s3i.56", 56, 56},
	{"c3i.1", 1, 2}, {"c3i.2", 2, 4}, {"c3i.4", 4, 8}, {"c3i.8", 8, 16}, {"c3i.16", 16, 32}, {"c3i.28", 28, 59}, {"c3i.56", 56, 118},
	{"g3i.1", 1, 4}, {"g3i.2", 2, 8}, {"g3i.4", 4, 16}, {"g3i.8", 8, 32}, {"g3i.16", 16, 59}, {"g3i.28", 28, 118}, {"g3i.56", 56, 236},
	{"m3i.1", 1, 8}, {"m3i.2", 2, 16}, {"m3i.4", 4, 32}, {"m3i.8", 8, 59}, {"m3i.16", 16, 118},
	{"b3i.1", 1, 16}, {"b3i.2", 2, 32}, {"b3i.4", 4, 59}, {"b3i.8", 8, 118}, {"b3i.16", 16, 236},
}

// Size is what an instance class provides.
type Size struct {
	VCPU  int
	RAMGB float64
}

// burstable sizes differ from the regular pattern and between generations.
var burstable = map[string]Size{
	"t2.nano": {1, 0.5}, "t2.micro": {1, 1}, "t2.small": {1, 2}, "t2.medium": {2, 4},
	"t2.large": {2, 8}, "t2.xlarge": {4, 16}, "t2.2xlarge": {8, 32},
	"nano": {2, 0.5}, "micro": {2, 1}, "small": {2, 2}, "medium": {2, 4},
	"large": {2, 8}, "xlarge": {4, 16}, "2xlarge": {8, 32},
}

// memory per vCPU by family letter for the regular families.
var familyRatio = map[byte]float64{
	'm': 4,  // general purpose
	'c': 2,  // compute optimised
	'r': 8,  // memory optimised
	'x': 16, // large memory
	'z': 8,
	'i': 8, // storage optimised, memory close to r
}

// ParseAWS returns vCPU and memory for an EC2, RDS (db.) or ElastiCache
// (cache.) instance class, for example "m6i.xlarge" or "db.r5.2xlarge".
func ParseAWS(class string) (Size, error) {
	class = strings.TrimPrefix(strings.TrimPrefix(class, "db."), "cache.")
	family, size, ok := strings.Cut(class, ".")
	if !ok || family == "" || size == "" {
		return Size{}, fmt.Errorf("%q is not an instance class", class)
	}
	if family[0] == 't' {
		if s, ok := burstable[class]; ok {
			return s, nil
		}
		if s, ok := burstable[size]; ok {
			return s, nil
		}
		return Size{}, fmt.Errorf("unknown burstable size %q", class)
	}
	ratio, ok := familyRatio[family[0]]
	if !ok {
		return Size{}, fmt.Errorf("no mapping for instance family %q (GPU and special families need a manual choice)", family)
	}
	vcpu, err := vcpuFromSize(size)
	if err != nil {
		return Size{}, fmt.Errorf("%q: %w", class, err)
	}
	return Size{VCPU: vcpu, RAMGB: float64(vcpu) * ratio}, nil
}

func vcpuFromSize(size string) (int, error) {
	switch size {
	case "medium":
		return 1, nil
	case "large":
		return 2, nil
	case "xlarge":
		return 4, nil
	}
	if n, ok := strings.CutSuffix(size, "xlarge"); ok {
		k, err := strconv.Atoi(n)
		if err == nil && k > 0 {
			return 4 * k, nil
		}
	}
	return 0, fmt.Errorf("unknown size %q", size)
}

// Closest returns the smallest STACKIT machine type that has at least the
// vCPU and memory of s, preferring the family whose ratio is nearest. exact
// is false when no type covers s and the largest one in the family was used.
func Closest(s Size) (m MachineType, exact bool) {
	want := s.RAMGB / float64(max(s.VCPU, 1))
	// Pick the family with the ratio closest on a log scale: 3 GB per vCPU is
	// closer to 4 than to 2.
	bestFamily := ""
	bestDist := math.Inf(1)
	for _, t := range stackitTypes {
		d := math.Abs(math.Log2(t.Ratio()) - math.Log2(want))
		if d < bestDist-1e-9 {
			bestDist, bestFamily = d, family(t.Name)
		}
	}
	var candidates []MachineType
	for _, t := range stackitTypes {
		if family(t.Name) == bestFamily || (bestFamily == "s3i" && t.Name == "t3i.1") {
			candidates = append(candidates, t)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].VCPU < candidates[j].VCPU })
	for _, t := range candidates {
		// Allow 10% less memory: STACKIT's larger types have 59 or 118 GB
		// where AWS has 64 or 128, about 8% less.
		if t.VCPU >= s.VCPU && t.RAMGB >= s.RAMGB*0.9 {
			return t, true
		}
	}
	return candidates[len(candidates)-1], false
}

func family(name string) string {
	f, _, _ := strings.Cut(name, ".")
	if f == "t3i" {
		return "s3i"
	}
	return f
}

// FlexFlavor returns the cpu.ram flavor id used by PostgreSQL Flex, MongoDB
// Flex and SQL Server Flex, rounded up to the sizes those services offer.
func FlexFlavor(s Size) string {
	cpu := 1
	for cpu < s.VCPU && cpu < 16 {
		cpu *= 2
	}
	ram := 4
	for float64(ram) < s.RAMGB && ram < 128 {
		ram *= 2
	}
	if ram < cpu*2 {
		ram = cpu * 2
	}
	return fmt.Sprintf("%d.%d", cpu, ram)
}

// Region maps an AWS region to the STACKIT region that keeps the data in
// the same legal area, and says how good the match is.
func Region(aws string) (stackit string, note string) {
	switch aws {
	case "eu-central-1":
		return "eu01", "Frankfurt to STACKIT EU01 (Germany): same country"
	case "eu-central-2":
		return "eu02", "Zurich to STACKIT EU02 (Austria): both outside Germany, check contracts that name Switzerland"
	case "":
		return "eu01", "AWS region not set as a constant in the provider block, assumed Germany"
	}
	if strings.HasPrefix(aws, "eu-") {
		return "eu01", aws + " is in the EU, STACKIT EU01 (Germany) keeps the data in the EU"
	}
	return "eu01", aws + " is outside the EU: moving to STACKIT EU01 changes the data location, check latency for users there"
}

// Zone maps an AWS availability zone like eu-central-1b to a STACKIT zone.
func Zone(az, stackitRegion string) string {
	if az == "" {
		return stackitRegion + "-1"
	}
	switch az[len(az)-1] {
	case 'b':
		return stackitRegion + "-2"
	case 'c':
		return stackitRegion + "-3"
	default:
		return stackitRegion + "-1"
	}
}
