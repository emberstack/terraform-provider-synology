// Package iso builds ISO 9660 images in memory: a primary volume with Level 1
// names, which every reader understands, and a Joliet supplementary volume
// that keeps each name exactly as given, case and punctuation included. Linux,
// cloud-init's NoCloud data source and Windows read the Joliet names.
//
// Images are deterministic: the same label and files always give the same
// bytes. Timestamps are fixed, entries are sorted, and nothing about the
// machine that builds the image enters it.
package iso

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	sector = 2048
	// systemSectors are the 16 sectors before the first volume descriptor.
	systemSectors = 16
	// MaxLabel is the longest volume label, in characters: Joliet holds 16.
	MaxLabel = 16
	// MaxName is the longest name of one file or folder, in UTF-16 units, as
	// Joliet allows.
	MaxName = 64
	// MaxDepth is the deepest a file may lie: ISO 9660 allows eight levels of
	// folders, the root included.
	MaxDepth = 8
	// MaxPath is the longest relative path, in bytes.
	MaxPath = 240
)

// Fixed identifiers and the fixed date every image carries.
var (
	application = "TERRAFORM-PROVIDER-SYNOLOGY"
	fixedDate   = [7]byte{100, 1, 1, 0, 0, 0, 0} // 2000-01-01 00:00:00 UTC
	fixedStamp  = "2000010100000000"
)

// File is one file of an image: its path relative to the image's root, with
// "/" between folders, and its content.
type File struct {
	Path string
	Data []byte
}

// CheckLabel returns why label cannot be a volume label, or "": 1 to 16
// letters, digits, underscores or hyphens.
func CheckLabel(label string) string {
	if label == "" || len(label) > MaxLabel {
		return fmt.Sprintf("must be 1 to %d characters", MaxLabel)
	}

	for _, r := range label {
		if !isLabelRune(r) {
			return "may hold only letters, digits, underscores and hyphens"
		}
	}

	return ""
}

func isLabelRune(r rune) bool {
	return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-'
}

// CheckPath returns why p cannot be the path of a file in an image, or "":
// relative and clean, at most MaxDepth levels and MaxPath bytes, and each name
// at most MaxName UTF-16 units of the Basic Multilingual Plane, without a
// control character or any of * / : ; ? \.
func CheckPath(p string) string {
	switch {
	case p == "":
		return "must not be empty"
	case len(p) > MaxPath:
		return fmt.Sprintf("must be at most %d bytes", MaxPath)
	case strings.HasPrefix(p, "/"):
		return "must be relative, without a leading slash"
	case path.Clean(p) != p:
		return "must be clean: no trailing slash, empty segment, . or .."
	case !utf8.ValidString(p):
		return "must be valid UTF-8"
	}

	segments := strings.Split(p, "/")
	if len(segments) > MaxDepth {
		return fmt.Sprintf("must lie at most %d levels deep", MaxDepth)
	}

	for _, s := range segments {
		if s == "." || s == ".." {
			return "must not hold . or .."
		}

		units := 0

		for _, r := range s {
			if r < 0x20 || r == 0x7f || strings.ContainsRune(`*/:;?\`, r) {
				return "must not hold a control character or any of * : ; ? \\"
			}

			if r > 0xffff {
				return "must hold characters of the Basic Multilingual Plane only"
			}

			units++
		}

		if units > MaxName {
			return fmt.Sprintf("names must be at most %d characters", MaxName)
		}
	}

	return ""
}

// CheckTree returns the first of paths, in sorted order, that cannot lie in one
// image with the others, and why, or "" twice: a path given twice, or one below
// a path that is a file. Each path passes CheckPath.
func CheckTree(paths []string) (p, why string) {
	sorted := slices.Sorted(slices.Values(paths))

	files := make(map[string]bool, len(sorted))

	for _, p := range sorted {
		if files[p] {
			return p, "is given twice"
		}

		files[p] = true
	}

	for _, p := range sorted {
		for folder := path.Dir(p); folder != "." && folder != "/"; folder = path.Dir(folder) {
			if files[folder] {
				return p, fmt.Sprintf("lies below %q, which is a file", folder)
			}
		}
	}

	return "", ""
}

// node is a folder or file of the tree being written.
type node struct {
	name     string // as given (Joliet)
	short    string // Level 1 name of the primary volume, without ";1"
	dir      bool
	data     []byte
	parent   *node
	children []*node
	number   int // primary path-table number, folders only
	jnumber  int // Joliet path-table number

	extent  uint32 // file content, or the primary folder's records
	jextent uint32 // the Joliet folder's records
	size    uint32 // primary folder's record size, in bytes
	jsize   uint32
}

// BuildError is why Build refuses its input. Its message holds paths, sizes and
// fixed text, never a file's content.
type BuildError struct {
	what string
}

func buildErrorf(format string, args ...any) *BuildError {
	return &BuildError{what: fmt.Sprintf(format, args...)}
}

func (e *BuildError) Error() string { return e.what }

// SafeError marks the message as free of secrets.
func (e *BuildError) SafeError() {}

// Build returns the image of files with the volume label. Folders are made
// for every path's parents. It refuses an invalid label or path, a path given
// twice, and a file where a folder is needed.
func Build(label string, files []File) ([]byte, error) {
	if why := CheckLabel(label); why != "" {
		return nil, buildErrorf("volume label %s", why)
	}

	paths := make([]string, 0, len(files))

	for _, f := range files {
		if why := CheckPath(f.Path); why != "" {
			return nil, buildErrorf("path %q %s", f.Path, why)
		}

		// ISO 9660 records a file's size in 32 bits; the conversions below
		// rely on this check.
		if uint64(len(f.Data)) > math.MaxUint32 {
			return nil, buildErrorf("path %q holds %d bytes; an ISO 9660 file holds less than 4 GiB", f.Path, len(f.Data))
		}

		paths = append(paths, f.Path)
	}

	if p, why := CheckTree(paths); why != "" {
		return nil, buildErrorf("path %q %s", p, why)
	}

	root := &node{dir: true}
	for _, f := range files {
		root.add(strings.Split(f.Path, "/"), f.Data)
	}

	root.nameAll()
	folders, jfolders := folderOrder(root, false), folderOrder(root, true)

	// Path tables and folders, then file content.
	ptSize := pathTableSize(folders, false)
	jptSize := pathTableSize(jfolders, true)
	ptSectors := sectors(ptSize)
	jptSectors := sectors(jptSize)

	next := uint32(systemSectors + 3) // PVD, Joliet SVD, terminator
	lPT := next
	next += ptSectors
	mPT := next
	next += ptSectors
	jlPT := next
	next += jptSectors
	jmPT := next
	next += jptSectors

	// A directory's recorded length is its whole extent, in whole sectors.
	for _, d := range folders {
		d.size = sectors(dirSize(d, false)) * sector
		d.extent = next
		next += sectors(d.size)
	}

	for _, d := range jfolders {
		d.jsize = sectors(dirSize(d, true)) * sector
		d.jextent = next
		next += sectors(d.jsize)
	}

	var all []*node
	root.walkFiles(func(n *node) { all = append(all, n) })

	for _, n := range all {
		if len(n.data) == 0 {
			continue
		}

		n.extent = next
		next += sectors(uint32(len(n.data))) //nolint:gosec // Build refuses a file of 4 GiB or more.
	}

	img := make([]byte, int(next)*sector)

	writeVolumeDescriptor(img[systemSectors*sector:], label, root, false, next, ptSize, lPT, mPT)
	writeVolumeDescriptor(img[(systemSectors+1)*sector:], label, root, true, next, jptSize, jlPT, jmPT)

	term := img[(systemSectors+2)*sector:]
	term[0] = 255
	copy(term[1:6], "CD001")
	term[6] = 1

	writePathTable(img[int(lPT)*sector:], folders, false, binary.LittleEndian)
	writePathTable(img[int(mPT)*sector:], folders, false, binary.BigEndian)
	writePathTable(img[int(jlPT)*sector:], jfolders, true, binary.LittleEndian)
	writePathTable(img[int(jmPT)*sector:], jfolders, true, binary.BigEndian)

	for _, d := range folders {
		writeDir(img[int(d.extent)*sector:], d, false)
		writeDir(img[int(d.jextent)*sector:], d, true)
	}

	for _, n := range all {
		copy(img[int(n.extent)*sector:], n.data)
	}

	return img, nil
}

func sectors(n uint32) uint32 {
	return (n + sector - 1) / sector
}

// add puts the file at the path segments below d, in a tree CheckTree accepts.
func (d *node) add(segments []string, data []byte) {
	if len(segments) == 1 {
		d.children = append(d.children, &node{name: segments[0], data: data, parent: d})
		return
	}

	for _, c := range d.children {
		if c.name == segments[0] {
			c.add(segments[1:], data)
			return
		}
	}

	child := &node{name: segments[0], dir: true, parent: d}
	d.children = append(d.children, child)
	child.add(segments[1:], data)
}

// nameAll gives every node below d a unique Level 1 name.
func (d *node) nameAll() {
	assignShortNames(d.children)

	for _, c := range d.children {
		if c.dir {
			c.nameAll()
		}
	}
}

// folderOrder returns the folders in path-table order for one volume: by
// level, then parent, then identifier, and numbers them from 1.
func folderOrder(root *node, joliet bool) []*node {
	folders := []*node{root}

	for i := 0; i < len(folders); i++ {
		f := folders[i]
		if joliet {
			f.jnumber = i + 1
		} else {
			f.number = i + 1
		}

		for _, c := range sortedFor(f, joliet) {
			if c.dir {
				folders = append(folders, c)
			}
		}
	}

	return folders
}

func (d *node) walkFiles(fn func(*node)) {
	sorted := slices.Clone(d.children)
	slices.SortFunc(sorted, func(a, b *node) int { return strings.Compare(a.name, b.name) })

	for _, c := range sorted {
		if c.dir {
			c.walkFiles(fn)
		} else {
			fn(c)
		}
	}
}

// assignShortNames gives each node a Level 1 name: an 8.3 name of upper-case
// letters, digits and underscores, made unique among its siblings with a
// numeric tail.
func assignShortNames(nodes []*node) {
	ordered := slices.Clone(nodes)
	slices.SortFunc(ordered, func(a, b *node) int { return strings.Compare(a.name, b.name) })

	used := map[string]bool{}

	for _, n := range ordered {
		base, ext := n.name, ""
		if !n.dir {
			if i := strings.LastIndex(n.name, "."); i > 0 {
				base, ext = n.name[:i], n.name[i+1:]
			}
		}

		base, ext = dChars(base, 8), dChars(ext, 3)
		if base == "" {
			base = "_"
		}

		short := joinShort(base, ext, n.dir)

		for i := 1; used[short]; i++ {
			tail := "~" + strconv.Itoa(i)
			b := base
			if len(b)+len(tail) > 8 {
				b = b[:8-len(tail)]
			}

			short = joinShort(strings.ReplaceAll(b+tail, "~", "_"), ext, n.dir)
		}

		used[short] = true
		n.short = short
	}
}

func joinShort(base, ext string, dir bool) string {
	if dir || ext == "" {
		return base
	}

	return base + "." + ext
}

// dChars maps s to at most limit ISO 9660 d-characters.
func dChars(s string, limit int) string {
	var b strings.Builder

	for _, r := range strings.ToUpper(s) {
		if b.Len() == limit {
			break
		}

		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}

	return b.String()
}

// ident returns the file identifier a record carries for n.
func ident(n *node, joliet bool) []byte {
	if joliet {
		return ucs2(n.name)
	}

	if n.dir {
		return []byte(n.short)
	}

	if !strings.Contains(n.short, ".") {
		return []byte(n.short + ".;1")
	}

	return []byte(n.short + ";1")
}

func ucs2(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 2*len(units))

	for i, u := range units {
		binary.BigEndian.PutUint16(out[2*i:], u)
	}

	return out
}

func recordLen(idLen int) int {
	n := 33 + idLen
	if n%2 == 1 {
		n++
	}

	return n
}

// dirSize returns the size of d's records: "." and "..", then one per
// child, none crossing a sector boundary.
func dirSize(d *node, joliet bool) uint32 {
	used := 2 * recordLen(1)

	for _, c := range sortedFor(d, joliet) {
		n := recordLen(len(ident(c, joliet)))
		if used%sector+n > sector {
			used += sector - used%sector
		}

		used += n
	}

	return uint32(used) //nolint:gosec // Records under 256 bytes each: overflowing needs millions of children.
}

// sortedFor returns d's children in record order: by identifier bytes.
func sortedFor(d *node, joliet bool) []*node {
	out := slices.Clone(d.children)
	slices.SortFunc(out, func(a, b *node) int { return bytes.Compare(ident(a, joliet), ident(b, joliet)) })

	return out
}

func both32(b []byte, v uint32) {
	binary.LittleEndian.PutUint32(b, v)
	binary.BigEndian.PutUint32(b[4:], v)
}

func both16(b []byte, v uint16) {
	binary.LittleEndian.PutUint16(b, v)
	binary.BigEndian.PutUint16(b[2:], v)
}

// writeRecord writes one directory record and returns its length.
func writeRecord(b []byte, extent, size uint32, dir bool, id []byte) int {
	n := recordLen(len(id))
	b[0] = byte(n) //nolint:gosec // An identifier is at most 2*MaxName bytes, so a record is under 256.
	both32(b[2:], extent)
	both32(b[10:], size)
	copy(b[18:25], fixedDate[:])

	if dir {
		b[25] = 2
	}

	both16(b[28:], 1)
	b[32] = byte(len(id)) //nolint:gosec // At most 2*MaxName bytes (CheckPath).
	copy(b[33:], id)

	return n
}

func extentOf(n *node, joliet bool) (uint32, uint32) {
	switch {
	case !n.dir:
		return n.extent, uint32(len(n.data)) //nolint:gosec // Build refuses a file of 4 GiB or more.
	case joliet:
		return n.jextent, n.jsize
	default:
		return n.extent, n.size
	}
}

func writeDir(b []byte, d *node, joliet bool) {
	self, selfSize := extentOf(d, joliet)

	parent := d
	if d.parent != nil {
		parent = d.parent
	}

	pext, psize := extentOf(parent, joliet)

	off := writeRecord(b, self, selfSize, true, []byte{0})
	off += writeRecord(b[off:], pext, psize, true, []byte{1})

	for _, c := range sortedFor(d, joliet) {
		id := ident(c, joliet)
		if off%sector+recordLen(len(id)) > sector {
			off += sector - off%sector
		}

		ext, size := extentOf(c, joliet)
		off += writeRecord(b[off:], ext, size, c.dir, id)
	}
}

func pathTableSize(folders []*node, joliet bool) uint32 {
	size := 0

	for _, d := range folders {
		idLen := 1
		if d.parent != nil {
			idLen = len(ident(d, joliet))
		}

		size += 8 + idLen + idLen%2
	}

	return uint32(size)
}

func writePathTable(b []byte, folders []*node, joliet bool, order binary.ByteOrder) {
	off := 0

	for _, d := range folders {
		id, parent := []byte{0}, 1
		if d.parent != nil {
			id, parent = ident(d, joliet), d.parent.number
			if joliet {
				parent = d.parent.jnumber
			}
		}

		extent, _ := extentOf(d, joliet)

		b[off] = byte(len(id)) //nolint:gosec // At most 2*MaxName bytes (CheckPath).
		order.PutUint32(b[off+2:], extent)
		order.PutUint16(b[off+6:], uint16(parent))
		copy(b[off+8:], id)
		off += 8 + len(id) + len(id)%2
	}
}

// padded returns s in a field of n bytes: as a-characters padded with spaces,
// or for Joliet as UCS-2 padded with UCS-2 spaces.
func padded(s string, n int, joliet bool) []byte {
	out := make([]byte, n)

	if !joliet {
		for i := range out {
			out[i] = ' '
		}

		copy(out, s)

		return out
	}

	for i := 0; i+1 < n; i += 2 {
		out[i], out[i+1] = 0, ' '
	}

	copy(out, ucs2(s))

	return out
}

func writeVolumeDescriptor(b []byte, label string, root *node, joliet bool, total, ptSize, lPT, mPT uint32) {
	b[0] = 1
	if joliet {
		b[0] = 2
	}

	copy(b[1:6], "CD001")
	b[6] = 1
	copy(b[8:40], padded("", 32, joliet))
	copy(b[40:72], padded(label, 32, joliet))
	both32(b[80:], total)

	if joliet {
		copy(b[88:91], "%/E") // UCS-2 Level 3
	}

	both16(b[120:], 1)      // volume set size
	both16(b[124:], 1)      // volume sequence number
	both16(b[128:], sector) // logical block size
	both32(b[132:], ptSize)
	binary.LittleEndian.PutUint32(b[140:], lPT)
	binary.BigEndian.PutUint32(b[148:], mPT)

	ext, size := extentOf(root, joliet)
	writeRecord(b[156:], ext, size, true, []byte{0})

	copy(b[190:318], padded("", 128, joliet)) // volume set
	copy(b[318:446], padded("", 128, joliet)) // publisher
	copy(b[446:574], padded("", 128, joliet)) // data preparer
	copy(b[574:702], padded(application, 128, joliet))
	copy(b[702:739], padded("", 37, joliet)) // copyright file
	copy(b[739:776], padded("", 37, joliet)) // abstract file
	copy(b[776:813], padded("", 37, joliet)) // bibliographic file

	for _, at := range []int{813, 830} { // creation, modification
		copy(b[at:at+16], fixedStamp)
	}

	for _, at := range []int{847, 864} { // expiration, effective: not specified
		copy(b[at:at+16], "0000000000000000")
	}

	b[881] = 1 // file structure version
}
