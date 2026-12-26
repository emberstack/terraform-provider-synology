package filestation

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// taskBudget bounds how long a move or a recursive delete waits for DSM's
// task: a move between shared folders copies the data, and either can walk a
// large tree. It is a variable so that a test can shorten it.
var taskBudget = 30 * time.Minute

// sameObject reports whether the entry DSM shows at a place a move could have
// left the object (at) is the object the resource manages: a move made
// outside this resource (such as its parent folder's) put it there, or a move
// of its own stopped there.
type sameObject func(ctx context.Context, e dsmfilestation.Entry, at place) (bool, error)

// sameCrtime binds an object by its creation time, which DSM keeps through a
// rename and a move: the entry is the object in state when it was created at
// the recorded second. DSM's times are whole seconds, and objects one apply
// creates side by side often share one. Under the object's name in state
// (leaf), which a parent folder's move keeps, name and second bind it. So
// does the second alone at a place the provider's own steps could have left
// it at (made): that place was free when they began, so no other entry held
// its name. Under another name the entry could be a sibling of the same
// second that held that name, so it binds only when nothing else in its
// folder was created in that second, and is ambiguous otherwise. None of
// these singles the object out alone: locate binds it only where no other
// place it checks could hold it too.
func sameCrtime(c *client.Client, recorded types.String, leaf string) sameObject {
	return func(ctx context.Context, e dsmfilestation.Entry, at place) (bool, error) {
		if !kit.Known(recorded) || e.CrTime == nil || unixTime(*e.CrTime) != recorded.ValueString() {
			return false, nil
		}

		folder, name := dsmfilestation.Split(e.Path)
		if name == leaf || at.made {
			return true, nil
		}

		siblings, err := dsmfilestation.Entries(ctx, c, folder)
		if err != nil {
			return false, err
		}

		for _, s := range siblings {
			if s.Path != e.Path && s.CrTime != nil && *s.CrTime == *e.CrTime {
				return false, &ambiguousError{folder: folder}
			}
		}

		return true, nil
	}
}

// sameContent binds an object by its content (byContent) and, half way
// through a move, by its creation time (byTime) too: there an unrelated copy
// with the same content could stand where the object would be.
func sameContent(byContent, byTime sameObject) sameObject {
	return func(ctx context.Context, e dsmfilestation.Entry, at place) (bool, error) {
		if at.halfWay {
			if ok, err := byTime(ctx, e, at); !ok || err != nil {
				return false, err
			}
		}

		return byContent(ctx, e, at)
	}
}

// ambiguousError is a binding that more than one entry matches: entries of
// one folder created in the same second (folder), or entries at more than one
// of the places a moved object could stand (paths).
type ambiguousError struct {
	folder string
	paths  []string
}

func (e *ambiguousError) Error() string {
	if len(e.paths) > 0 {
		return fmt.Sprintf("DSM shows %s, and each could be the one Terraform manages: each has its creation second, at a place the move "+
			"could have left it. The provider cannot tell which one it is, and takes none of them for it", quotedList(e.paths))
	}

	return fmt.Sprintf("folder %s holds more than one entry created in the same second as the one Terraform manages, so the provider "+
		"cannot tell which one it is, and takes none of them for it", e.folder)
}

// SafeError marks the message as free of secrets: it names paths only.
func (e *ambiguousError) SafeError() {}

// refuseAmbiguous reports a binding that more than one entry matches, for a
// resource whose state keeps statePath.
func refuseAmbiguous(err *ambiguousError, kind, statePath string, diags *diag.Diagnostics) {
	diags.AddAttributeError(tfpath.Root("path"), "Cannot tell the moved "+kind+" apart",
		fmt.Sprintf("%s. State keeps %q: once DSM shows no %s there, the next refresh forgets it, and a create never takes over an "+
			"existing path. Then add an import block for the path that holds it.", err.Error(), statePath, kind))
}

// quotedList quotes paths and joins them for a message.
func quotedList(paths []string) string {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = fmt.Sprintf("%q", p)
	}

	return strings.Join(quoted, ", ")
}

// move is one change of the path of a managed file or folder: a rename in the
// same folder, a move to another folder, or both.
type move struct {
	data *kit.ProviderData
	// oldPath is the path state holds, newPath the planned one.
	oldPath, newPath string
	isDir            bool
	// same recognises the object where a move could have left it.
	same sameObject
}

// kind names the object in diagnostics.
func (m move) kind() string {
	if m.isDir {
		return "folder"
	}

	return "file"
}

// moveOutcome is how a move ended. Any but moveDone comes with an error in
// the diagnostics.
type moveOutcome int

const (
	// moveNone: the object is at its old path, or was not found. State keeps
	// the old path.
	moveNone moveOutcome = iota
	// moveFollowed: the move stopped with the object at another path, which
	// state takes: a refresh would forget the object at the old one.
	moveFollowed
	// moveDone: the object is at the planned path.
	moveDone
)

// moveResult is a move's outcome, with the entry state takes unless the
// outcome is moveNone.
type moveResult struct {
	outcome moveOutcome
	entry   dsmfilestation.Entry
}

// relocate carries the move out. The read decides every outcome: a move whose
// reply was lost is never sent again.
func (m move) relocate(ctx context.Context, diags *diag.Diagnostics) moveResult {
	from, res, found := m.find(ctx, diags)
	if !found {
		return res
	}

	if from.MountPointType != nil && *from.MountPointType != "" {
		diags.AddError("A mount point is not moved", fmt.Sprintf("%q is a mount point. Unmount it before moving it.", from.Path))
		return m.stopHalfWay(from, diags)
	}

	// A move between shared folders copies, then deletes through whatever is
	// mounted inside: a folder that holds a mount point is not moved.
	if m.isDir && !refuseMountInside(ctx, m.data.Client, from, "moved", diags) {
		return m.stopHalfWay(from, diags)
	}

	return m.send(ctx, from, diags)
}

// find returns where the object is, for the move to start from: at the old
// path, or half way to the new one. It returns false when there is nothing
// left to send, with the result the move ends with: the object is at the
// planned path already, which another resource's move can bring about, or an
// error in diags says why the move does not start. An object at the planned
// path that is not the one Terraform manages is refused, never adopted.
func (m move) find(ctx context.Context, diags *diag.Diagnostics) (dsmfilestation.Entry, moveResult, bool) {
	c, kind := m.data.Client, m.kind()

	none := func() (dsmfilestation.Entry, moveResult, bool) {
		return dsmfilestation.Entry{}, moveResult{}, false
	}

	from, fromFound, err := dsmfilestation.Stat(ctx, c, m.oldPath)
	if err != nil {
		kit.AddError(diags, "Reading DSM before the move", err)
		return none()
	}

	to, toFound, err := dsmfilestation.Stat(ctx, c, m.newPath)
	if err != nil {
		kit.AddError(diags, "Reading DSM before the move", err)
		return none()
	}

	switch {
	case fromFound && toFound:
		diags.AddAttributeError(tfpath.Root("path"), "Destination exists",
			fmt.Sprintf("DSM already has something at %q, so the %s at %q is not moved there. The provider never overwrites or adopts an existing path; "+
				"remove it in DSM, or choose another path.", m.newPath, kind, m.oldPath))

		return none()
	case fromFound && from.IsDir != m.isDir:
		diags.AddError("Nothing to move", fmt.Sprintf("%q is not a %s on DSM, so it is not moved.", m.oldPath, kind))
		return none()
	case fromFound:
		return from, moveResult{}, true
	}

	// The object left oldPath: a parent folder's move took it along, or a move
	// whose reply was lost went part or all of the way.
	e, ok, err := locate(ctx, c, movePlaces(m.oldPath, m.newPath), m.isDir, m.same)

	var ambiguous *ambiguousError

	switch {
	case errors.As(err, &ambiguous):
		refuseAmbiguous(ambiguous, kind, m.oldPath, diags)
		return none()
	case err != nil:
		kit.AddError(diags, "Reading DSM before the move", err)
		return none()
	case !ok && toFound && to.IsDir != m.isDir:
		diags.AddAttributeError(tfpath.Root("path"), "Destination exists", existsDetail(m.newPath, to.IsDir))
		return none()
	case !ok && toFound:
		diags.AddAttributeError(tfpath.Root("path"), "Destination exists",
			fmt.Sprintf("The %s at %q is gone, and %q holds a %s that is not the one Terraform manages. The provider never adopts an existing path: "+
				"remove it in DSM, or forget this resource with a removed block and import the path instead.", kind, m.oldPath, m.newPath, kind))

		return none()
	case !ok:
		if !refuseUnlessShareThere(ctx, c, m.oldPath, "moved", diags) {
			diags.AddError("Nothing to move", fmt.Sprintf("DSM has nothing at %q or at %q. Refresh to see what Terraform plans next.", m.oldPath, m.newPath))
		}

		return none()
	case e.Path == m.newPath:
		return dsmfilestation.Entry{}, moveResult{outcome: moveDone, entry: e}, false
	case toFound:
		diags.AddAttributeError(tfpath.Root("path"), "Destination exists",
			fmt.Sprintf("The %s is at %q, half way to %q, and %q holds something else, so the move stops there. Free %q in DSM, "+
				"or choose another path.", kind, e.Path, m.newPath, m.newPath, m.newPath))

		return dsmfilestation.Entry{}, m.stopHalfWay(e, diags), false
	}

	// The rest is done from where it is.
	return e, moveResult{}, true
}

// send sends the steps that take the object from where find found it to the
// planned path, and confirms them by reading DSM.
func (m move) send(ctx context.Context, from dsmfilestation.Entry, diags *diag.Diagnostics) moveResult {
	c, kind := m.data.Client, m.kind()

	st := m.steps(ctx, from.Path)
	if st.refused != nil {
		// A refusal of the second of two steps leaves the object half way.
		diags.Append(st.refused)
		return m.stopHalfWay(m.stoppedAt(ctx, from, st, diags), diags)
	}

	var arrived dsmfilestation.Entry

	done, readErr := kit.Converge(ctx, budgetFor(st.err, m.data.Budget(readBackBudget)), func(ctx context.Context) (bool, error) {
		_, oldThere, err := dsmfilestation.Stat(ctx, c, from.Path)
		if err != nil {
			return false, err
		}

		// After two steps, the object must have left where the first put it
		// too: until then, whatever stands at newPath is not the object.
		if st.via != "" {
			if _, viaThere, err := dsmfilestation.Stat(ctx, c, st.via); err != nil || viaThere {
				return false, err
			}
		}

		e, newThere, err := dsmfilestation.Stat(ctx, c, m.newPath)
		arrived = e

		return !oldThere && newThere, err
	})

	if readErr != nil {
		if st.err != nil {
			kit.AddError(diags, "Moving DSM "+kind, st.err)
		}

		kit.AddError(diags, "Reading DSM after the move", readErr)

		return moveResult{}
	}

	if done {
		if st.err != nil {
			kit.AddWarning(diags, "DSM reported an error, but the move took effect", st.err)
		}

		return moveResult{outcome: moveDone, entry: arrived}
	}

	res := m.resultAt(m.stoppedAt(ctx, from, st, diags))

	statePath := m.oldPath
	if res.outcome == moveFollowed {
		statePath = res.entry.Path
	}

	places := []string{from.Path}
	if st.via != "" {
		places = append(places, st.via)
	}

	detail := moveIncomplete(kind, statePath, append(places, m.newPath), m.newPath)

	if st.err != nil {
		kit.AddError(diags, "Moving DSM "+kind, st.err)
		diags.AddError("The move did not complete", detail)
	} else {
		diags.AddError("DSM accepted the move, but did not show it", detail)
	}

	return res
}

// moveIncomplete explains a move to newPath that DSM did not show done, for
// a resource whose state holds statePath; places are where the object could
// be.
func moveIncomplete(kind, statePath string, places []string, newPath string) string {
	return fmt.Sprintf("The %s is not shown at %q alone: check %s in DSM. State holds %q, so while the %s is there, the next "+
		"plan starts from there. Anywhere else, the next refresh forgets it, and a create never takes over an existing path: then add "+
		"an import block for %q once DSM shows the %s there.", kind, newPath, quotedList(places), statePath, kind, newPath, kind)
}

// resultAt is the result of a move that stopped with the object at e (empty
// when it was not found).
func (m move) resultAt(e dsmfilestation.Entry) moveResult {
	if e.Path == "" || e.Path == m.oldPath {
		return moveResult{}
	}

	return moveResult{outcome: moveFollowed, entry: e}
}

// stopHalfWay is resultAt with a warning that says where state follows the
// object.
func (m move) stopHalfWay(e dsmfilestation.Entry, diags *diag.Diagnostics) moveResult {
	res := m.resultAt(e)
	if res.outcome == moveFollowed {
		diags.AddWarning("State follows the "+m.kind(),
			fmt.Sprintf("The move stopped, and DSM last showed the %s at %q, so state now holds that path: the next plan starts from there.", m.kind(), e.Path))
	}

	return res
}

// stoppedAt returns where the object of a move that stopped is now, when that
// is not oldPath, which state keeps. The steps st began with the object at
// from, and could only have left it there, at st.via, or at newPath when
// st.reached. The provider read via and newPath free before sending the
// steps, so there, as at from, the object's type and creation second bind it
// whatever else its folder holds (same decides: an object bound by its
// content binds by its content, and at via by its second too); an entry that
// arrived there since can still bind and make the stop ambiguous. The object
// binds where exactly one of the places holds it. When more than one could
// hold it, diags says so and it binds none. It returns an empty entry while
// the object is at oldPath, when it is found nowhere, when it binds none, or
// when DSM cannot be read: state keeps oldPath then, and the next refresh
// decides.
func (m move) stoppedAt(ctx context.Context, from dsmfilestation.Entry, st stepsResult, diags *diag.Diagnostics) dsmfilestation.Entry {
	c, kind := m.data.Client, m.kind()

	var places []place
	if st.via != "" {
		places = append(places, place{path: st.via, halfWay: true, made: true})
	}

	if st.reached {
		places = append(places, place{path: m.newPath, made: true})
	}

	e, moved, err := locate(ctx, c, places, m.isDir, m.same)

	var ambiguous *ambiguousError

	switch {
	case errors.As(err, &ambiguous):
		refuseAmbiguous(ambiguous, kind, m.oldPath, diags)
		return dsmfilestation.Entry{}
	case err != nil:
		return dsmfilestation.Entry{}
	}

	at, there, err := dsmfilestation.Stat(ctx, c, from.Path)
	if err != nil {
		return dsmfilestation.Entry{}
	}

	there = there && at.IsDir == from.IsDir && sameCreationSecond(at.CrTime, from.CrTime)

	switch {
	case there && moved:
		refuseAmbiguous(&ambiguousError{paths: []string{from.Path, e.Path}}, kind, m.oldPath, diags)
		return dsmfilestation.Entry{}
	case there && at.Path != m.oldPath:
		return at
	case moved:
		return e
	}

	return dsmfilestation.Entry{}
}

// sameCreationSecond reports whether two creation times DSM reported are
// equal.
func sameCreationSecond(a, b *int64) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// place is where the object of a move may stand; halfWay marks a place other
// than its planned path, and made one where the provider's own steps could
// have left it, which was free when they began.
type place struct {
	path    string
	halfWay bool
	made    bool
}

// movePlaces are the places where the object of a move from oldPath to
// newPath may stand once oldPath is gone: under its own name in the new
// folder, where a parent folder's move takes it; at newPath; and under the
// new name in the old folder, renamed but not moved.
func movePlaces(oldPath, newPath string) []place {
	oldDir, oldLeaf := dsmfilestation.Split(oldPath)
	newDir, newLeaf := dsmfilestation.Split(newPath)

	if oldDir == newDir || oldLeaf == newLeaf {
		return []place{{path: newPath}}
	}

	return []place{
		{path: newDir + "/" + oldLeaf, halfWay: true},
		{path: newPath},
		{path: oldDir + "/" + newLeaf, halfWay: true},
	}
}

// locate returns the entry at the one place where same binds the object. It
// checks every place and binds only when exactly one could hold the object:
// when more than one binds, or an entry's folder holds others of its second,
// it binds none and returns an *ambiguousError. Other errors are DSM's.
func locate(ctx context.Context, c *client.Client, places []place, isDir bool, same sameObject) (dsmfilestation.Entry, bool, error) {
	var (
		bound      []dsmfilestation.Entry
		candidates []string
		crowded    *ambiguousError
	)

	for _, pl := range places {
		e, found, err := dsmfilestation.Stat(ctx, c, pl.path)
		if err != nil {
			return dsmfilestation.Entry{}, false, err
		}

		if !found || e.IsDir != isDir {
			continue
		}

		ok, err := same(ctx, e, pl)

		var ambiguous *ambiguousError

		switch {
		case errors.As(err, &ambiguous):
			crowded = ambiguous
			candidates = append(candidates, pl.path)
		case err != nil:
			return dsmfilestation.Entry{}, false, err
		case ok:
			bound = append(bound, e)
			candidates = append(candidates, pl.path)
		}
	}

	switch {
	case len(candidates) > 1:
		return dsmfilestation.Entry{}, false, &ambiguousError{paths: candidates}
	case crowded != nil:
		return dsmfilestation.Entry{}, false, crowded
	case len(bound) == 1:
		return bound[0], true, nil
	}

	return dsmfilestation.Entry{}, false, nil
}

// budgetFor returns the read-back budget after a move or a recursive delete:
// a refusal is read once, anything else until the budget runs out.
func budgetFor(writeErr error, budget time.Duration) time.Duration {
	if writeErr != nil && !taskOutcomeUnknown(writeErr) {
		return 0
	}

	return budget
}

// taskOutcomeUnknown reports whether a task's error leaves what it did for a
// read to find out: its start's reply was lost, DSM dropped it, the wait for
// it ended first, or it failed, which can happen part way.
func taskOutcomeUnknown(err error) bool {
	return client.OutcomeUnknown(err) || dsmfilestation.IsTaskGone(err) || errors.As(err, new(*dsmfilestation.TaskTimeoutError)) ||
		errors.As(err, new(*dsmfilestation.WaitStoppedError)) || errors.As(err, new(*dsmfilestation.TaskFailedError))
}

// refuseMountInside reports, and returns false for, a folder that holds a
// mount point: any mount DSM lists, ISO or remote, whose mount point lies in
// the folder. A mount point that is not an absolute path lies in no folder.
//
// DSM takes all three operations. A recursive delete ends in code 900 after it
// deleted what lies beside the mount, which did not show in the recycle bin at
// the place DSM moves a deleted folder to. A move to another shared folder
// copies what the mount shows and leaves the mount where it was. After a rename
// or a move within the shared folder the image shows at the new path, but
// Mount.List keeps the old one.
func refuseMountInside(ctx context.Context, c *client.Client, folder dsmfilestation.Entry, action string, diags *diag.Diagnostics) bool {
	mounts, err := dsmfilestation.ListMounts(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM mounts", err)
		return false
	}

	for _, m := range mounts.All() {
		if !path.IsAbs(m.MountPoint) {
			continue
		}

		if folder.RealPath == "" {
			diags.AddError("Cannot check the folder for mount points",
				fmt.Sprintf("DSM did not report where %q lies on its volume, so the provider cannot tell whether it holds a mount point, and it is not %s.", folder.Path, action))

			return false
		}

		if dsmfilestation.Within(path.Clean(m.MountPoint), folder.RealPath) {
			diags.AddError("Folder holds a mount point",
				fmt.Sprintf("%q holds a mount point, and is not %s: DSM would do only part of it, or lose track of the mount. "+
					"Unmount it first, for example by destroying its synology_filestation_iso_mount.", folder.Path, action))

			return false
		}
	}

	return true
}

// stepsResult is what sending the steps of a move came to.
type stepsResult struct {
	// via is the place the first of two steps makes, set once that step was
	// sent and DSM did not refuse it: the second can stop with the object
	// there.
	via string
	// reached is whether the step into the planned path (the only step, or
	// the second of two) was sent and DSM did not refuse it: only then can the
	// object be there.
	reached bool
	// refused is a refusal the provider can explain, nil when there was none.
	refused diag.Diagnostic
	// err is any other error, for the read to decide.
	err error
}

// steps sends the rename, the move, or both, that take the object from src,
// where DSM shows it, to the planned path, which is free.
func (m move) steps(ctx context.Context, src string) stepsResult {
	c := m.data.Client
	oldDir, oldLeaf := dsmfilestation.Split(src)
	newDir, newLeaf := dsmfilestation.Split(m.newPath)

	switch {
	case oldDir == newDir:
		refused, err := renameStep(ctx, c, src, newLeaf)
		return stepsResult{reached: refused == nil, refused: refused, err: err}
	case oldLeaf == newLeaf:
		refused, err := moveStep(ctx, c, src, newDir)
		return stepsResult{reached: refused == nil, refused: refused, err: err}
	}

	// Both change: move first when the old name is free in the new folder,
	// otherwise rename first when the new name is free in the old folder.
	movedFirst, renamedFirst := newDir+"/"+oldLeaf, oldDir+"/"+newLeaf

	_, takenThere, err := dsmfilestation.Stat(ctx, c, movedFirst)
	if err != nil {
		return stepsResult{err: err}
	}

	if !takenThere {
		return twoSteps(movedFirst,
			func() (diag.Diagnostic, error) { return moveStep(ctx, c, src, newDir) },
			func() (diag.Diagnostic, error) { return renameStep(ctx, c, movedFirst, newLeaf) })
	}

	_, takenHere, err := dsmfilestation.Stat(ctx, c, renamedFirst)
	if err != nil {
		return stepsResult{err: err}
	}

	if takenHere {
		return stepsResult{refused: diag.NewAttributeErrorDiagnostic(tfpath.Root("path"), "Cannot move and rename in one step",
			fmt.Sprintf("Folder %s already holds %q and folder %s already holds %q, so %q cannot reach %q without overwriting. "+
				"Move it in two applies, through a free name.", newDir, oldLeaf, oldDir, newLeaf, src, m.newPath))}
	}

	return twoSteps(renamedFirst,
		func() (diag.Diagnostic, error) { return renameStep(ctx, c, src, newLeaf) },
		func() (diag.Diagnostic, error) { return moveStep(ctx, c, renamedFirst, newDir) })
}

// twoSteps sends first, which takes the object to via, and then second. When
// the first is refused, or leaves its outcome to the read, the second is not
// sent.
func twoSteps(via string, first, second func() (diag.Diagnostic, error)) stepsResult {
	refused, err := first()

	switch {
	case refused != nil:
		return stepsResult{refused: refused}
	case err != nil:
		return stepsResult{via: via, err: err}
	}

	refused, err = second()

	return stepsResult{via: via, reached: refused == nil, refused: refused, err: err}
}

// renameStep renames p to leaf in its folder. It returns a refusal it can
// explain as a diagnostic, and any other error as it is.
func renameStep(ctx context.Context, c *client.Client, p, leaf string) (diag.Diagnostic, error) {
	err := dsmfilestation.Rename(ctx, c, p, leaf)
	if client.ErrorCode(err) == dsmfilestation.CodeRenameFailed && slices.Contains(client.InnerCodes(err), dsmfilestation.CodeExists) {
		return diag.NewAttributeErrorDiagnostic(tfpath.Root("path"), "Destination exists",
			fmt.Sprintf("DSM has something named %q in %q already, so %q is not renamed.", leaf, path.Dir(p), p)), nil
	}

	return nil, err
}

// moveStep moves p into the folder dest, and returns what renameStep does.
func moveStep(ctx context.Context, c *client.Client, p, dest string) (diag.Diagnostic, error) {
	err := dsmfilestation.Move(ctx, c, p, dest, taskBudget)

	switch {
	case client.ErrorCode(err) == dsmfilestation.CodeMoveNoDestination:
		return diag.NewAttributeErrorDiagnostic(tfpath.Root("path"), "Destination folder is missing",
			fmt.Sprintf("Folder %s does not exist, so %q is not moved there. Create it first, for example with a synology_filestation_folder "+
				"resource that this one refers to.", dest, p)), nil
	case client.ErrorCode(err) == dsmfilestation.CodeMoveFailed && slices.Contains(client.InnerCodes(err), dsmfilestation.CodeMoveConflict):
		return diag.NewAttributeErrorDiagnostic(tfpath.Root("path"), "Destination exists",
			fmt.Sprintf("Folder %s already holds something named %q, so %q is not moved there.", dest, path.Base(p), p)), nil
	}

	return nil, err
}

// movePlan plans a changed path: the id follows it, and the real path is
// known after the move. A move to another shared folder may be a copy, when
// the two lie on different volumes, so the creation time is known after it.
func movePlan(oldPath, newPath types.String, id, realPath, createdTime *types.String, diags *diag.Diagnostics) {
	if newPath.Equal(oldPath) {
		return
	}

	*id = newPath
	*realPath = types.StringUnknown()

	if newPath.IsUnknown() || dsmfilestation.CheckPath(newPath.ValueString()) != "" || dsmfilestation.CheckPath(oldPath.ValueString()) != "" {
		*createdTime = types.StringUnknown()
		return
	}

	// No time in state (as for a folder imported while mounted) is DSM's to
	// fill in after the move.
	if createdTime.IsNull() || dsmfilestation.ShareRoot(newPath.ValueString()) != dsmfilestation.ShareRoot(oldPath.ValueString()) {
		*createdTime = types.StringUnknown()
	}

	checkMoveTarget(oldPath.ValueString(), newPath.ValueString(), diags)
}

// checkMoveTarget reports, at plan time, a move into the object's own
// subtree.
func checkMoveTarget(oldPath, newPath string, diags *diag.Diagnostics) {
	if dsmfilestation.Within(newPath, oldPath) {
		diags.AddAttributeError(tfpath.Root("path"), "Cannot move a folder into itself",
			fmt.Sprintf("%q lies inside %q, which cannot be moved into itself.", newPath, oldPath))
	}
}

// moveNote is moveLimits in one sentence, for the path attribute of a folder
// or file (kind). It feeds descriptions only.
func moveNote(kind string) string {
	return "A move that stops part way can leave the " + kind + " at another path: state follows it there when the provider finds it, and " +
		"otherwise the next refresh forgets it, to be imported from where it is (see the description of this resource)."
}

// moveLimits describes, for a folder, file or image (kind), what a move leaves
// to the user; anew is what a create makes in the object's place. It feeds
// descriptions only.
func moveLimits(kind, anew string) string {
	return "If DSM finishes a stopped move later, somewhere the provider did not find the " + kind + ", the next refresh forgets " +
		"it. When the step DSM finished late was the first of a move and rename (such as a copy between volumes that outlasted the " +
		"provider's wait), the planned path is still free, so the next apply creates the " + kind + " there anew, " + anew + ", and the " +
		"original stays where that step put it, unmanaged. When a plan made with `-refresh=false`, or a saved plan, moves the " + kind +
		" after it was deleted, or moved or renamed in DSM, the provider looks for it under its own name in the new folder, at its planned " +
		"path and under its new name in the old folder: if it is at none of them, a lone entry there that the provider recognises as " +
		"the " + kind + " is taken for it (and moved on to the planned path from elsewhere), and the " + kind + ", if it still exists, " +
		"is left unmanaged. A plan that refreshes forgets the missing " + kind + " instead, and plans a create. When two children " +
		"created in the same second that the provider recognises by creation time alone (two folders, or two files or images with " +
		"write-only content) trade names while their parent folder moves, the move is refused, naming both paths: the next refresh " +
		"forgets both, to be imported where the parent's move took them. If the " + kind + "'s own update did not run after its parent " +
		"folder's move (it waited for a failed update, or the apply was interrupted), the next refresh forgets it, to be imported " +
		"where the parent's move took it; if its planned path is free and nothing orders it after the failed update, the next apply " +
		"creates it there anew instead, " + anew + ", and the original stays where the parent's move took it."
}
