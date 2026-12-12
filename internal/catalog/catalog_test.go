package catalog

import "testing"

func TestParseAWS(t *testing.T) {
	tests := []struct {
		class string
		want  Size
	}{
		{"t3.micro", Size{2, 1}},
		{"t3.medium", Size{2, 4}},
		{"t2.micro", Size{1, 1}},
		{"t4g.large", Size{2, 8}},
		{"m5.large", Size{2, 8}},
		{"m6i.xlarge", Size{4, 16}},
		{"c6i.2xlarge", Size{8, 16}},
		{"r5.4xlarge", Size{16, 128}},
		{"db.m5.large", Size{2, 8}},
		{"db.r6g.xlarge", Size{4, 32}},
		{"cache.t3.small", Size{2, 2}},
		{"cache.r6g.large", Size{2, 16}},
	}
	for _, tt := range tests {
		got, err := ParseAWS(tt.class)
		if err != nil {
			t.Errorf("%s: %v", tt.class, err)
			continue
		}
		if got != tt.want {
			t.Errorf("%s = %+v, want %+v", tt.class, got, tt.want)
		}
	}
	for _, bad := range []string{"", "m5", "p4d.24xlarge", "m5.metal", "t3.huge"} {
		if _, err := ParseAWS(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestClosest(t *testing.T) {
	tests := []struct {
		in    Size
		want  string
		exact bool
	}{
		{Size{2, 8}, "g3i.2", true},     // m5.large
		{Size{4, 16}, "g3i.4", true},    // m6i.xlarge
		{Size{8, 16}, "c3i.8", true},    // c6i.2xlarge
		{Size{16, 128}, "m3i.16", true}, // r5.4xlarge, 118 GB is within tolerance
		{Size{2, 4}, "c3i.2", true},     // t3.medium
		{Size{2, 1}, "s3i.2", true},     // t3.micro: 1:0.5 rounds to the 1:1 family
		{Size{1, 1}, "t3i.1", true},     // t2.micro
		{Size{3, 12}, "g3i.4", true},    // odd size rounds up
		{Size{64, 512}, "m3i.16", false},
	}
	for _, tt := range tests {
		got, exact := Closest(tt.in)
		if got.Name != tt.want || exact != tt.exact {
			t.Errorf("Closest(%+v) = %s exact=%v, want %s exact=%v", tt.in, got.Name, exact, tt.want, tt.exact)
		}
	}
}

func TestFlexFlavor(t *testing.T) {
	for in, want := range map[Size]string{
		{2, 8}:    "2.8",
		{1, 1}:    "1.4",
		{4, 32}:   "4.32",
		{3, 12}:   "4.16",
		{16, 128}: "16.128",
	} {
		if got := FlexFlavor(in); got != want {
			t.Errorf("FlexFlavor(%+v) = %s, want %s", in, got, want)
		}
	}
}

func TestRegionAndZone(t *testing.T) {
	if r, _ := Region("eu-central-1"); r != "eu01" {
		t.Fatal(r)
	}
	if r, _ := Region("eu-central-2"); r != "eu02" {
		t.Fatal(r)
	}
	if _, note := Region("us-east-1"); note == "" {
		t.Fatal("expected a note for a non EU region")
	}
	if Zone("eu-central-1b", "eu01") != "eu01-2" || Zone("eu-central-1a", "eu01") != "eu01-1" || Zone("", "eu01") != "eu01-1" {
		t.Fatal("zone mapping changed")
	}
}
