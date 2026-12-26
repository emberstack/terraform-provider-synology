package iso_test

import (
	"bytes"
	"crypto/md5" //nolint:gosec // a fingerprint of test output, not a security check
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/iso"
)

// reader reads back the Joliet or primary tree of an image, as a kernel
// would: from the volume descriptor's root record, through directory records.
type reader struct {
	img    []byte
	joliet bool
}

func (r reader) descriptor(t *testing.T) []byte {
	t.Helper()

	for s := 16; s*2048 < len(r.img); s++ {
		d := r.img[s*2048 : (s+1)*2048]
		if string(d[1:6]) != "CD001" {
			t.Fatalf("sector %d is not a volume descriptor", s)
		}

		switch {
		case d[0] == 255:
			t.Fatalf("no descriptor of the wanted kind")
		case d[0] == 1 && !r.joliet, d[0] == 2 && r.joliet && string(d[88:91]) == "%/E":
			return d
		}
	}

	t.Fatal("no terminator")

	return nil
}

func (r reader) name(id []byte) string {
	if !r.joliet {
		return string(id)
	}

	units := make([]uint16, len(id)/2)
	for i := range units {
		units[i] = binary.BigEndian.Uint16(id[2*i:])
	}

	return string(utf16.Decode(units))
}

// walk returns every file below the record rec, by path.
func (r reader) walk(t *testing.T, rec []byte, prefix string, out map[string][]byte) {
	t.Helper()

	extent := binary.LittleEndian.Uint32(rec[2:])
	size := binary.LittleEndian.Uint32(rec[10:])

	if binary.BigEndian.Uint32(rec[6:]) != extent || binary.BigEndian.Uint32(rec[14:]) != size {
		t.Fatalf("both-endian fields disagree in %s", prefix)
	}

	data := r.img[int(extent)*2048 : int(extent)*2048+int(size)]

	for off := 0; off < len(data); {
		n := int(data[off])
		if n == 0 {
			off += 2048 - off%2048
			continue
		}

		child := data[off : off+n]
		id := child[33 : 33+int(child[32])]
		off += n

		if len(id) == 1 && id[0] <= 1 {
			continue
		}

		name := r.name(id)
		if child[25]&2 != 0 {
			r.walk(t, child, prefix+name+"/", out)
			continue
		}

		ext := binary.LittleEndian.Uint32(child[2:])
		sz := binary.LittleEndian.Uint32(child[10:])
		out[prefix+name] = r.img[int(ext)*2048 : int(ext)*2048+int(sz)]
	}
}

func (r reader) files(t *testing.T) (string, map[string][]byte) {
	t.Helper()

	d := r.descriptor(t)
	out := map[string][]byte{}
	r.walk(t, d[156:190], "", out)

	return strings.TrimRight(r.name(d[40:72]), " \x00"), out
}

func TestBuildReadsBack(t *testing.T) {
	files := []iso.File{
		{Path: "user-data", Data: []byte("#cloud-config\nhostname: tfacc\n")},
		{Path: "meta-data", Data: nil},
		{Path: "network-config", Data: []byte("version: 2\n")},
		{Path: "openstack/latest/meta_data.json", Data: []byte(`{"uuid":"x"}`)},
		{Path: "openstack/latest/user_data", Data: bytes.Repeat([]byte{0xff, 0x00}, 3000)},
		{Path: "Mixed Case ü.txt", Data: []byte("ü")},
		{Path: "a.very.long.file.name.with.dots.tar.gz", Data: []byte("1")},
		{Path: "a.very.long.file.name.with.dots.tar.bz", Data: []byte("2")},
	}

	img, err := iso.Build("cidata", files)
	if err != nil {
		t.Fatal(err)
	}

	if len(img)%2048 != 0 {
		t.Fatalf("image of %d bytes is not whole sectors", len(img))
	}

	label, got := reader{img: img, joliet: true}.files(t)
	if label != "cidata" {
		t.Errorf("Joliet label = %q", label)
	}

	if len(got) != len(files) {
		t.Errorf("Joliet tree has %d files, want %d: %v", len(got), len(files), keys(got))
	}

	for _, f := range files {
		if !bytes.Equal(got[f.Path], f.Data) {
			t.Errorf("Joliet %s = %d bytes, want %d", f.Path, len(got[f.Path]), len(f.Data))
		}
	}

	// The primary tree has the same content under Level 1 names, unique in
	// each folder.
	plabel, primary := reader{img: img}.files(t)
	if plabel != "cidata" {
		t.Errorf("primary label = %q", plabel)
	}

	if len(primary) != len(files) {
		t.Errorf("primary tree has %d files, want %d: %v", len(primary), len(files), keys(primary))
	}

	for name := range primary {
		for _, seg := range strings.Split(name, "/") {
			base := strings.TrimSuffix(seg, ";1")
			if strings.Trim(base, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.") != "" || len(base) > 12 {
				t.Errorf("primary name %q is not a Level 1 name", seg)
			}
		}
	}

	if !bytes.Equal(primary["USER_DAT.;1"], files[0].Data) {
		t.Errorf("primary USER_DAT = %q", primary["USER_DAT.;1"])
	}
}

// The same input gives the same bytes, whatever order the files come in.
func TestBuildIsDeterministic(t *testing.T) {
	a := []iso.File{{Path: "b", Data: []byte("2")}, {Path: "a/c", Data: []byte("3")}, {Path: "a/b", Data: []byte("1")}}
	b := []iso.File{a[2], a[0], a[1]}

	x, err := iso.Build("lbl", a)
	if err != nil {
		t.Fatal(err)
	}

	y, err := iso.Build("lbl", b)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(x, y) {
		t.Fatal("the same files in another order built another image")
	}

	// A fixed fingerprint: a change to the writer that changes images is a
	// change every managed image sees as drift, so it must be deliberate.
	sum := md5.Sum(x) //nolint:gosec // see the import
	if got := hex.EncodeToString(sum[:]); got != goldenMD5 {
		t.Errorf("image MD5 = %s, want %s", got, goldenMD5)
	}
}

const goldenMD5 = "8442904818d0669aee7a782fadaaa1d8"

func TestBuildRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		label string
		files []iso.File
	}{
		"empty label":         {"", nil},
		"long label":          {"abcdefghijklmnopq", nil},
		"label with a space":  {"a b", nil},
		"absolute path":       {"l", []iso.File{{Path: "/a"}}},
		"unclean path":        {"l", []iso.File{{Path: "a//b"}}},
		"dot dot":             {"l", []iso.File{{Path: "a/../b"}}},
		"trailing slash":      {"l", []iso.File{{Path: "a/"}}},
		"backslash":           {"l", []iso.File{{Path: `a\b`}}},
		"colon":               {"l", []iso.File{{Path: "a:b"}}},
		"control":             {"l", []iso.File{{Path: "a\x01"}}},
		"astral plane":        {"l", []iso.File{{Path: "a\U0001F600"}}},
		"invalid UTF-8":       {"l", []iso.File{{Path: "a\xff"}}},
		"long name":           {"l", []iso.File{{Path: strings.Repeat("n", 65)}}},
		"too deep":            {"l", []iso.File{{Path: "1/2/3/4/5/6/7/8/9"}}},
		"twice":               {"l", []iso.File{{Path: "a"}, {Path: "a"}}},
		"file as folder":      {"l", []iso.File{{Path: "a"}, {Path: "a/b"}}},
		"folder as file":      {"l", []iso.File{{Path: "a/b"}, {Path: "a"}}},
		"empty path":          {"l", []iso.File{{Path: ""}}},
		"dot":                 {"l", []iso.File{{Path: "."}}},
		"semicolon":           {"l", []iso.File{{Path: "a;1"}}},
		"question mark":       {"l", []iso.File{{Path: "a?"}}},
		"asterisk":            {"l", []iso.File{{Path: "a*"}}},
		"delete character":    {"l", []iso.File{{Path: "a\x7f"}}},
		"path over 240 bytes": {"l", []iso.File{{Path: strings.Repeat("abcdefghi/", 24) + "x"}}},
	} {
		_, err := iso.Build(tc.label, tc.files)
		if err == nil {
			t.Errorf("%s: built an image", name)
			continue
		}

		// Otherwise the diagnostic names the error's type, not the reason.
		if !client.IsSafe(err) {
			t.Errorf("%s: %T is not marked free of secrets", name, err)
		}
	}
}

// A folder whose records fill more than one sector still reads back.
func TestBuildLargeFolder(t *testing.T) {
	var files []iso.File
	for i := range 200 {
		files = append(files, iso.File{Path: fmt.Sprintf("dir/file-number-%03d.txt", i), Data: []byte{byte(i)}})
	}

	img, err := iso.Build("big", files)
	if err != nil {
		t.Fatal(err)
	}

	for _, joliet := range []bool{true, false} {
		_, got := reader{img: img, joliet: joliet}.files(t)
		if len(got) != len(files) {
			t.Errorf("joliet=%v: %d files, want %d", joliet, len(got), len(files))
		}
	}
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

// The image does not depend on the order of the files: shuffled input, with
// names whose Level 1 forms collide (case, long names, same 8.3 stem),
// folders and empty files, always builds the same bytes.
func TestBuildShuffled(t *testing.T) {
	files := []iso.File{
		{Path: "Config.yaml", Data: []byte("a")}, {Path: "config.yaml", Data: []byte("b")}, {Path: "config.yml", Data: []byte("c")},
		{Path: "configuration.yaml", Data: []byte("d")}, {Path: "config_1.yaml", Data: []byte("e")}, {Path: "a/b/c.txt", Data: nil},
		{Path: "a/B/c.txt", Data: []byte("f")}, {Path: "a/b c/ü.txt", Data: []byte("g")}, {Path: "A", Data: []byte("h")},
		{Path: "longlonglong1.txt", Data: []byte("i")}, {Path: "longlonglong2.txt", Data: []byte("j")}, {Path: ".hidden", Data: []byte("k")},
	}

	want, err := iso.Build("lbl", files)
	if err != nil {
		t.Fatal(err)
	}

	r := rand.New(rand.NewSource(1)) //nolint:gosec // A fixed seed shuffles test input; nothing secret.

	for i := 0; i < 200; i++ {
		shuffled := append([]iso.File(nil), files...)
		r.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })

		got, err := iso.Build("lbl", shuffled)
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(got, want) {
			t.Fatalf("permutation %d built another image", i)
		}
	}
}

// The error names the same path whatever the order of the input.
func TestCheckTree(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		paths []string
		p     string
		why   string
	}{
		{"nothing", nil, "", ""},
		{"files and folders", []string{"b", "a/b", "a/c/d", "a.txt"}, "", ""},
		{"twice", []string{"a", "b", "a"}, "a", "is given twice"},
		{"below a file", []string{"a/b", "a"}, "a/b", `lies below "a", which is a file`},
		{"deep below a file", []string{"z", "a/b", "a/b/c/d"}, "a/b/c/d", `lies below "a/b", which is a file`},
		{"two below files", []string{"b/x", "b", "a", "a/x"}, "a/x", `lies below "a", which is a file`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if p, why := iso.CheckTree(tc.paths); p != tc.p || why != tc.why {
				t.Errorf("got %q, %q; want %q, %q", p, why, tc.p, tc.why)
			}
		})
	}
}
