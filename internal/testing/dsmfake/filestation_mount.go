package dsmfake

import (
	"encoding/binary"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
)

// File Station ISO mounts. A mounted folder reads as a mount point and lists
// what the image holds at its top, as DSM does; the image can be deleted while
// it is mounted, and the mount stays.

type fsMount struct {
	source string
	auto   bool
	// failed is a mount whose mount at boot failed: DSM still lists it,
	// with auto_mount "fail", but nothing is mounted.
	failed bool
}

const (
	codeUnmountFailed = 424
	codeMountFailed   = 426
	codeMountNotEmpty = 441
	codeMountNoPath   = 1811
)

// mountedAt reports whether p is a mount point. Callers hold f.mu.
func (f *Fake) mountedAt(p string) bool {
	m, ok := f.fsx().mounts[p]
	return ok && !m.failed
}

// mountPointType is getinfo's mount_point_type for p. Callers hold f.mu.
func (f *Fake) mountPointType(p string) string {
	if f.mountedAt(p) {
		return "iso"
	}

	return ""
}

// mount serves SYNO.FileStation.Mount and Mount.List. Callers hold f.mu.
func (f *Fake) mount(w http.ResponseWriter, key string, form url.Values) {
	x := f.fsx()

	switch key {
	case "SYNO.FileStation.Mount.List.get":
		iso := []map[string]any{}

		points := make([]string, 0, len(x.mounts))
		for p := range x.mounts {
			points = append(points, p)
		}

		sort.Strings(points)

		for _, p := range points {
			m := x.mounts[p]

			auto := "no"

			switch {
			case m.failed:
				auto = "fail"
			case m.auto:
				auto = "yes"
			}

			iso = append(iso, map[string]any{
				"actor": f.Username, "auto_mount": auto, "date": 1796500000, "mount_point": f.volumeOf(p) + p,
				"source": f.volumeOf(m.source) + m.source, "type": "iso",
			})
		}

		replyOK(w, map[string]any{
			"mountConfig": map[string]any{"enable_iso_mount": !x.isoOff, "enable_remote_mount": true},
			"isoList":     iso, "remoteList": []map[string]any{},
		})
	case "SYNO.FileStation.Mount.mount_iso":
		source, ok1 := jsonValue[string](form, "source")
		point, ok2 := jsonValue[string](form, "mount_point")
		userSet, _ := jsonValue[bool](form, "user_set")

		if !ok1 || !ok2 {
			replyFail(w, 400)
			return
		}

		if !userSet {
			f.neverSent("mount_iso without user_set=true; the provider manages the mount point itself")
		}

		if x.isoOff {
			f.t.Errorf("dsmfake: mount_iso while ISO mounts are turned off; DSM's answer to that was never recorded")
		}

		n, found := f.node(point)

		switch {
		case !found:
			replyFail(w, codeMountNoPath)
			return
		case !n.dir:
			replyFail(w, codeMountNotEmpty)
			return
		case f.mountedAt(point) || len(f.children(point)) > 0:
			replyFail(w, codeMountNotEmpty)
			return
		}

		img, found := f.node(source)

		switch {
		case !found:
			replyFail(w, codeMountNoPath)
			return
		case !isISOImage(img.data):
			replyFail(w, codeMountFailed)
			return
		}

		auto, _ := jsonValue[bool](form, "auto_mount")
		x.mounts[point] = &fsMount{source: source, auto: auto, failed: x.mountFails[point]}
		delete(x.mountFails, point)

		replyOK(w, nil)
	case "SYNO.FileStation.Mount.unmount":
		// An entry whose mount failed is removed like any other (assumed;
		// DSM's File Station offers to unmount it).
		point, ok := jsonValue[string](form, "mount_point")
		if !ok {
			replyFail(w, 400)
			return
		}

		if t, _ := jsonValue[string](form, "mount_type"); t != "iso" {
			f.neverSent("Mount.unmount with mount_type %q; the provider unmounts ISO images only", t)
		}

		if _, listed := x.mounts[point]; !listed {
			replyFail(w, codeUnmountFailed)
			return
		}

		delete(x.mounts, point)
		replyOK(w, map[string]any{"UseDefPath": "no"})
	}
}

// AllowISOMounts sets whether Mount.List reports ISO mounts as allowed, as the
// setting in File Station does. What mount_iso answers while they are not was
// never recorded, so sending it then fails the test.
func (f *Fake) AllowISOMounts(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.fsx().isoOff = !on
}

// MountedImage returns the image mounted at the folder p, if any.
func (f *Fake) MountedImage(p string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	m, ok := f.fsx().mounts[p]
	if !ok {
		return "", false
	}

	return m.source, true
}

// MountISO mounts the image source at the folder p, as someone working in
// DSM would.
func (f *Fake) MountISO(source, p string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.fsx().mounts[p] = &fsMount{source: source}
}

// UnmountISO unmounts the folder p, as someone working in DSM would.
func (f *Fake) UnmountISO(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	delete(f.fsx().mounts, p)
}

// FailMount makes the mount at the folder p one whose mount at boot failed:
// DSM lists it with auto_mount "fail", and nothing is mounted. A mount_iso
// on p replaces it: DSM's own File Station, for every listed ISO mount whose
// folder is not a mount point, calls mount_iso with the same source and
// folder, without unmounting first (its handleMountList); not seen on DSM.
func (f *Fake) FailMount(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if m, ok := f.fsx().mounts[p]; ok {
		m.failed = true
	}
}

// MountFailsOnce makes the next mount_iso on the folder p answer success but
// leave a mount DSM lists as failed (auto_mount "fail"), with nothing
// mounted: a mount whose outcome the provider must read, not take from the
// reply. Not seen on DSM.
func (f *Fake) MountFailsOnce(p string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	x := f.fsx()
	if x.mountFails == nil {
		x.mountFails = map[string]bool{}
	}

	x.mountFails[p] = true
}

// IsMountPoint reports whether an image is mounted at the folder p: listed,
// and not failed.
func (f *Fake) IsMountPoint(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.mountedAt(p)
}

// mountedChildren returns the paths a mounted folder lists: the top of the
// image's ISO 9660 tree (its Joliet names when it has them), or one file,
// image.bin, for an image the fake cannot read. Callers hold f.mu.
func (f *Fake) mountedChildren(point string) []string {
	m := f.fsx().mounts[point]

	img, ok := f.fs[m.source]
	if !ok {
		return nil
	}

	names := isoRootNames(img.data)
	if names == nil {
		names = []isoEntry{{name: "image.bin"}}
	}

	out := make([]string, 0, len(names))
	for _, e := range names {
		out = append(out, point+"/"+e.name)
	}

	sort.Strings(out)

	return out
}

// inMount returns a node for p when p lies at the top of a mounted image.
// Callers hold f.mu.
func (f *Fake) inMount(p string) (*fsNode, bool) {
	point := path.Dir(p)
	if !f.mountedAt(point) {
		return nil, false
	}

	img := f.fs[f.fsx().mounts[point].source]
	if img == nil {
		return nil, false
	}

	names := isoRootNames(img.data)
	if names == nil {
		names = []isoEntry{{name: "image.bin"}}
	}

	for _, e := range names {
		if e.name == path.Base(p) {
			return &fsNode{dir: e.dir, data: make([]byte, e.size), crtime: img.crtime}, true
		}
	}

	return nil, false
}

// entryTimes are getinfo's times of the node n at p. A folder an image is
// mounted on shows the times of the image's root folder, as DSM does, not
// its own. Callers hold f.mu.
func (f *Fake) entryTimes(p string, n *fsNode) map[string]any {
	t := n.crtime

	if f.mountedAt(p) {
		if img := f.fs[f.fsx().mounts[p].source]; img != nil {
			if root, ok := isoRootTime(img.data); ok {
				t = root
			}
		}
	}

	return map[string]any{"atime": t, "mtime": t, "ctime": t, "crtime": t}
}

const isoSector = 2048

// isISOImage reports whether img starts an ISO 9660 image: its first volume
// descriptor, after 16 sectors, carries the standard's identifier.
func isISOImage(img []byte) bool {
	return len(img) >= 17*isoSector && string(img[16*isoSector+1:16*isoSector+6]) == "CD001"
}

// isoRootTime reads the recording time of an ISO 9660 image's root folder,
// in Unix seconds.
func isoRootTime(img []byte) (int64, bool) {
	if !isISOImage(img) {
		return 0, false
	}

	d := img[16*isoSector+156+18 : 16*isoSector+156+25]

	// The offset from GMT, in 15-minute steps, is a signed byte.
	quarters := int(d[6])
	if quarters > 127 {
		quarters -= 256
	}

	offset := time.Duration(quarters) * 15 * time.Minute

	return time.Date(1900+int(d[0]), time.Month(d[1]), int(d[2]), int(d[3]), int(d[4]), int(d[5]), 0, time.UTC).Add(-offset).Unix(), true
}

type isoEntry struct {
	name string
	dir  bool
	size int
}

// isoRootNames reads the root folder of an ISO 9660 image: from its Joliet
// volume descriptor when it has one, else from the primary one. It returns
// nil for anything it cannot read.
func isoRootNames(img []byte) []isoEntry {
	const sector = isoSector

	var root []byte

	joliet := false

	for at := 16 * sector; at+sector <= len(img); at += sector {
		d := img[at : at+sector]
		if string(d[1:6]) != "CD001" || d[0] == 255 {
			break
		}

		if d[0] == 1 && root == nil {
			root = d[156:190]
		}

		if d[0] == 2 && d[88] == '%' && d[89] == '/' {
			root, joliet = d[156:190], true
		}
	}

	if root == nil {
		return nil
	}

	start, size := int(binary.LittleEndian.Uint32(root[2:6]))*sector, int(binary.LittleEndian.Uint32(root[10:14]))
	if start < 0 || size < 0 || start+size > len(img) {
		return nil
	}

	dir := img[start : start+size]

	var out []isoEntry

	for i := 0; i < len(dir); {
		n := int(dir[i])
		if n == 0 {
			// Records do not cross a sector: the next one starts the next.
			i = (i/sector + 1) * sector
			continue
		}

		if i+n > len(dir) || n < 34 {
			return nil
		}

		r := dir[i : i+n]
		nameLen := int(r[32])

		if 33+nameLen > n {
			return nil
		}

		raw := r[33 : 33+nameLen]
		i += n

		if nameLen == 1 && (raw[0] == 0 || raw[0] == 1) {
			continue
		}

		name := string(raw)
		if joliet {
			units := make([]uint16, 0, nameLen/2)
			for j := 0; j+1 < nameLen; j += 2 {
				units = append(units, binary.BigEndian.Uint16(raw[j:]))
			}

			name = string(utf16.Decode(units))
		}

		name, _, _ = strings.Cut(name, ";")
		out = append(out, isoEntry{name: strings.TrimSuffix(name, "."), dir: r[25]&2 != 0, size: int(binary.LittleEndian.Uint32(r[10:14]))})
	}

	return out
}
