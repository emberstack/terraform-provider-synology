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

// moveBudget bounds how long a move waits for DSM: a move between shared
// folders copies the data, so it can take a while.
const moveBudget = 30 * time.Minute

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
		if recorded.IsNull() || recorded.IsUnknown() || e.CrTime == nil || unixTime(*e.CrTime) != recorded.ValueString() {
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

// relocate moves the file or folder from old to new (a rename in the same
// folder, a move to another folder, or both) and returns the entry at new and
// true. The read decides every outcome: a move whose reply was lost is never
// sent again. When old is gone and new holds the same object (same), another
// resource's move already took it there; any other object at new is refused,
// never adopted. When the move stops with the object found away from old, it
// returns that entry and false, for state to follow the object there (a
// refresh would forget it at old); otherwise an empty entry. The object is
// found only where exactly one place could hold it.
func relocate(ctx context.Context, data *kit.ProviderData, oldPath, newPath string, isDir bool, same sameObject, diags *diag.Diagnostics) (dsmfilestation.Entry, bool) {
	c := data.Client

	kind := "file"
	if isDir {
		kind = "folder"
	}

	from, fromFound, err := dsmfilestation.Stat(ctx, c, oldPath)
	if err != nil {
		kit.AddError(diags, "Reading DSM before the move", err)
		return dsmfilestation.Entry{}, false
	}

	to, toFound, err := dsmfilestation.Stat(ctx, c, newPath)
	if err != nil {
		kit.AddError(diags, "Reading DSM before the move", err)
		return dsmfilestation.Entry{}, false
	}

	// src is where the object is now: oldPath, or half way to newPath, where
	// halfWay holds it.
	src := oldPath

	var halfWay dsmfilestation.Entry

	switch {
	case fromFound && toFound:
		diags.AddAttributeError(tfpath.Root("path"), "Destination exists",
			fmt.Sprintf("DSM already has something at %q, so the %s at %q is not moved there. The provider never overwrites or adopts an existing path; "+
				"remove it in DSM, or choose another path.", newPath, kind, oldPath))

		return dsmfilestation.Entry{}, false
	case !fromFound:
		// The object left oldPath: a parent folder's move took it along, or
		// a move whose reply was lost went part or all of the way.
		e, ok, err := locate(ctx, c, movePlaces(oldPath, newPath), isDir, same)

		var ambiguous *ambiguousError

		switch {
		case errors.As(err, &ambiguous):
			refuseAmbiguous(ambiguous, kind, oldPath, diags)
			return dsmfilestation.Entry{}, false
		case err != nil:
			kit.AddError(diags, "Reading DSM before the move", err)
			return dsmfilestation.Entry{}, false
		}

		at := e.Path

		switch {
		case !ok && toFound && to.IsDir != isDir:
			diags.AddAttributeError(tfpath.Root("path"), "Destination exists", existsDetail(newPath, to.IsDir))
			return dsmfilestation.Entry{}, false
		case !ok && toFound:
			diags.AddAttributeError(tfpath.Root("path"), "Destination exists",
				fmt.Sprintf("The %s at %q is gone, and %q holds a %s that is not the one Terraform manages. The provider never adopts an existing path: "+
					"remove it in DSM, or forget this resource with a removed block and import the path instead.", kind, oldPath, newPath, kind))

			return dsmfilestation.Entry{}, false
		case !ok:
			refuseWhileUnavailable(ctx, c, oldPath, diags)

			if !diags.HasError() {
				diags.AddError("Nothing to move", fmt.Sprintf("DSM has nothing at %q or at %q. Refresh to see what Terraform plans next.", oldPath, newPath))
			}

			return dsmfilestation.Entry{}, false
		case at == newPath:
			// Moved already, as with a folder whose parent folder moved.
			return e, true
		case toFound:
			diags.AddAttributeError(tfpath.Root("path"), "Destination exists",
				fmt.Sprintf("The %s is at %q, half way to %q, and %q holds something else, so the move stops there. Free %q in DSM, "+
					"or choose another path.", kind, at, newPath, newPath, newPath))

			return stopHalfWay(e, kind, diags)
		}

		// The rest is done from where it is.
		src, from, halfWay = at, e, e
	case from.IsDir != isDir:
		diags.AddError("Nothing to move", fmt.Sprintf("%q is not a %s on DSM, so it is not moved.", oldPath, kind))
		return dsmfilestation.Entry{}, false
	}

	if from.MountPointType != nil && *from.MountPointType != "" {
		diags.AddError("A mount point is not moved", fmt.Sprintf("%q is a mount point. Unmount it before moving it.", src))
		return stopHalfWay(halfWay, kind, diags)
	}

	// A move between shared folders copies, then deletes through whatever is
	// mounted inside: a folder that holds a mount point is not moved.
	if isDir && !refuseMountInside(ctx, c, from, "moved", diags) {
		return stopHalfWay(halfWay, kind, diags)
	}

	via, reached, writeErr := moveSteps(ctx, c, src, newPath, moveBudget, diags)

	reachable := newPath
	if !reached {
		reachable = ""
	}

	if diags.HasError() {
		// A refusal of the second of two steps leaves the object half way.
		return stopHalfWay(stoppedAt(ctx, c, oldPath, from, via, reachable, isDir, same, kind, diags), kind, diags)
	}

	var moved dsmfilestation.Entry

	done, readErr := kit.Converge(ctx, budgetFor(writeErr, data.Budget(readBackBudget)), func(ctx context.Context) (bool, error) {
		_, oldThere, err := dsmfilestation.Stat(ctx, c, src)
		if err != nil {
			return false, err
		}

		// After two steps, the object must have left where the first put it
		// too: until then, whatever stands at newPath is not the object.
		if via != "" {
			if _, viaThere, err := dsmfilestation.Stat(ctx, c, via); err != nil || viaThere {
				return false, err
			}
		}

		e, newThere, err := dsmfilestation.Stat(ctx, c, newPath)
		moved = e

		return !oldThere && newThere, err
	})

	switch {
	case readErr != nil:
		if writeErr != nil {
			kit.AddError(diags, "Moving DSM "+kind, writeErr)
		}

		kit.AddError(diags, "Reading DSM after the move", readErr)

		return dsmfilestation.Entry{}, false
	case done && writeErr != nil:
		kit.AddWarning(diags, "DSM reported an error, but the move took effect", writeErr)
	case !done:
		at := stoppedAt(ctx, c, oldPath, from, via, reachable, isDir, same, kind, diags)

		statePath := oldPath
		if at.Path != "" {
			statePath = at.Path
		}

		places := []string{src}
		if via != "" {
			places = append(places, via)
		}

		places = append(places, newPath)

		if writeErr != nil {
			kit.AddError(diags, "Moving DSM "+kind, writeErr)
			diags.AddError("The move did not complete", moveIncomplete(kind, statePath, places, newPath))
		} else {
			diags.AddError("DSM accepted the move, but did not show it", moveIncomplete(kind, statePath, places, newPath))
		}

		return at, false
	}

	return moved, true
}

// moveIncomplete explains a move to newPath that DSM did not show done, for
// a resource whose state holds statePath; places are where the object could
// be.
func moveIncomplete(kind, statePath string, places []string, newPath string) string {
	return fmt.Sprintf("The %s is not shown at %q alone: check %s in DSM. State holds %q, so while the %s is there, the next "+
		"plan starts from there. Anywhere else, the next refresh forgets it, and a create never takes over an existing path: then add "+
		"an import block for %q once DSM shows the %s there.", kind, newPath, quotedList(places), statePath, kind, newPath, kind)
}

// stopHalfWay ends a move that stops with the object at e (empty when state
// keeps the old path), and says that state follows it there.
func stopHalfWay(e dsmfilestation.Entry, kind string, diags *diag.Diagnostics) (dsmfilestation.Entry, bool) {
	if e.Path != "" {
		diags.AddWarning("State follows the "+kind,
			fmt.Sprintf("The move stopped, and DSM last showed the %s at %q, so state now holds that path: the next plan starts from there.", kind, e.Path))
	}

	return e, false
}

// stoppedAt returns where the object of a move that stopped is now, when
// that is not oldPath, which state keeps. The steps began with the object at
// from, and could only have left it there, at via (the place the first of
// two steps makes, once that step was sent and DSM did not refuse it; empty
// otherwise), or at newPath (empty unless the step into it was sent and DSM
// did not refuse it). The provider read via and newPath free before sending
// the steps, so there, as at from, the object's type and creation second
// bind it whatever else its folder holds (same decides: an object bound by
// its content binds by its content, and at via by its second too); an entry
// that arrived there since can still bind and make the stop ambiguous. The
// object binds where exactly one of the places holds it. When more than one
// could hold it, diags says so and it binds none. It returns an empty entry
// while the object is at oldPath, when it is found nowhere, when it binds
// none, or when DSM cannot be read: state keeps oldPath then, and the next
// refresh decides.
func stoppedAt(ctx context.Context, c *client.Client, oldPath string, from dsmfilestation.Entry, via, newPath string, isDir bool, same sameObject, kind string, diags *diag.Diagnostics) dsmfilestation.Entry {
	var places []place
	if via != "" {
		places = append(places, place{via, true, true})
	}

	if newPath != "" {
		places = append(places, place{newPath, false, true})
	}

	e, moved, err := locate(ctx, c, places, isDir, same)

	var ambiguous *ambiguousError

	switch {
	case errors.As(err, &ambiguous):
		refuseAmbiguous(ambiguous, kind, oldPath, diags)
		return dsmfilestation.Entry{}
	case err != nil:
		return dsmfilestation.Entry{}
	}

	at, there, err := dsmfilestation.Stat(ctx, c, from.Path)
	if err != nil {
		return dsmfilestation.Entry{}
	}

	there = there && at.IsDir == from.IsDir && sameSecond(at.CrTime, from.CrTime)

	switch {
	case there && moved:
		refuseAmbiguous(&ambiguousError{paths: []string{from.Path, e.Path}}, kind, oldPath, diags)
		return dsmfilestation.Entry{}
	case there && at.Path != oldPath:
		return at
	case moved:
		return e
	}

	return dsmfilestation.Entry{}
}

// sameSecond reports whether two creation times DSM reported are equal.
func sameSecond(a, b *int64) bool {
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

	places := []place{{newPath, false, false}}
	if oldDir != newDir && oldLeaf != newLeaf {
		places = []place{{newDir + "/" + oldLeaf, true, false}, {newPath, false, false}, {oldDir + "/" + newLeaf, true, false}}
	}

	return places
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

// budgetFor returns the read-back budget after a move: a refusal is read
// once, anything else until the budget runs out.
func budgetFor(writeErr error, budget time.Duration) time.Duration {
	if writeErr != nil && !moveOutcomeUnknown(writeErr) {
		return 0
	}

	return budget
}

// refuseMountInside reports, and returns false for, a folder that holds a
// mount point: any mount DSM lists, ISO or remote, whose mount point lies in
// the folder. It fails closed on a mount point it cannot compare.
func refuseMountInside(ctx context.Context, c *client.Client, folder dsmfilestation.Entry, action string, diags *diag.Diagnostics) bool {
	mounts, err := dsmfilestation.ListMounts(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM mounts", err)
		return false
	}

	for _, m := range mounts.All() {
		if !strings.HasPrefix(m.MountPoint, "/") || path.Clean(m.MountPoint) != m.MountPoint {
			diags.AddError("Cannot check the folder for mount points",
				fmt.Sprintf("DSM lists a mount without a clean mount point, so the provider cannot tell whether %q holds one, and it is not %s.", folder.Path, action))

			return false
		}

		if dsmfilestation.Within(m.MountPoint, folder.RealPath) {
			diags.AddError("Folder holds a mount point",
				fmt.Sprintf("%q holds a mount point, and is not %s: that would go through what the mount shows. "+
					"Unmount it first, for example by destroying its synology_filestation_iso_mount.", folder.Path, action))

			return false
		}
	}

	return true
}

func moveOutcomeUnknown(err error) bool {
	var failed *dsmfilestation.TaskFailedError

	return client.OutcomeUnknown(err) || dsmfilestation.IsTaskGone(err) || errors.As(err, new(*dsmfilestation.TaskTimeoutError)) || errors.As(err, &failed)
}

// moveSteps sends the rename, the move, or both, for a path whose old place
// holds it and whose new place is free. A refusal it can explain becomes a
// diagnostic; any other error is returned for the read to decide. For two
// steps it also returns the place the first makes (via), once that step was
// sent and not refused: the second can stop with the object there. It
// reports whether the step into newPath (the only step, or the second of
// two) was sent and not refused: only then can the object be at newPath.
func moveSteps(ctx context.Context, c *client.Client, oldPath, newPath string, budget time.Duration, diags *diag.Diagnostics) (string, bool, error) {
	oldDir, oldLeaf := dsmfilestation.Split(oldPath)
	newDir, newLeaf := dsmfilestation.Split(newPath)

	rename := func(p, leaf string) error {
		err := dsmfilestation.Rename(ctx, c, p, leaf)
		if client.ErrorCode(err) == dsmfilestation.CodeRenameFailed && slices.Contains(client.InnerCodes(err), dsmfilestation.CodeExists) {
			diags.AddAttributeError(tfpath.Root("path"), "Destination exists",
				fmt.Sprintf("DSM has something named %q in %q already, so %q is not renamed.", leaf, path.Dir(p), p))

			return nil
		}

		return err
	}

	move := func(p, dest string) error {
		err := dsmfilestation.Move(ctx, c, p, dest, budget)

		switch {
		case client.ErrorCode(err) == dsmfilestation.CodeMoveNoDestination:
			diags.AddAttributeError(tfpath.Root("path"), "Destination folder is missing",
				fmt.Sprintf("Folder %s does not exist, so %q is not moved there. Create it first, for example with a synology_filestation_folder "+
					"resource that this one refers to.", dest, p))

			return nil
		case client.ErrorCode(err) == dsmfilestation.CodeMoveFailed && slices.Contains(client.InnerCodes(err), dsmfilestation.CodeMoveConflict):
			diags.AddAttributeError(tfpath.Root("path"), "Destination exists",
				fmt.Sprintf("Folder %s already holds something named %q, so %q is not moved there.", dest, path.Base(p), p))

			return nil
		}

		return err
	}

	switch {
	case oldDir == newDir:
		err := rename(oldPath, newLeaf)
		return "", !diags.HasError(), err
	case oldLeaf == newLeaf:
		err := move(oldPath, newDir)
		return "", !diags.HasError(), err
	}

	// Both change: move first when the old name is free in the new folder,
	// otherwise rename first when the new name is free in the old folder.
	_, takenThere, err := dsmfilestation.Stat(ctx, c, newDir+"/"+oldLeaf)
	if err != nil {
		return "", false, err
	}

	if !takenThere {
		via := newDir + "/" + oldLeaf

		if err := move(oldPath, newDir); err != nil || diags.HasError() {
			return made(via, err), false, err
		}

		err := rename(via, newLeaf)

		return via, !diags.HasError(), err
	}

	_, takenHere, err := dsmfilestation.Stat(ctx, c, oldDir+"/"+newLeaf)
	if err != nil {
		return "", false, err
	}

	if takenHere {
		diags.AddAttributeError(tfpath.Root("path"), "Cannot move and rename in one step",
			fmt.Sprintf("Folder %s already holds %q and folder %s already holds %q, so %q cannot reach %q without overwriting. "+
				"Move it in two applies, through a free name.", newDir, oldLeaf, oldDir, newLeaf, oldPath, newPath))

		return "", false, nil
	}

	via := oldDir + "/" + newLeaf

	if err := rename(oldPath, newLeaf); err != nil || diags.HasError() {
		return made(via, err), false, err
	}

	err = move(via, newDir)

	return via, !diags.HasError(), err
}

// made returns via for a first step that may have taken effect, one whose
// outcome err leaves to the read; a step refused with a diagnostic (err nil)
// made nothing.
func made(via string, err error) string {
	if err == nil {
		return ""
	}

	return via
}

// checkMoveTarget reports, at plan time, a move into the object's own
// subtree.
func checkMoveTarget(oldPath, newPath string, diags *diag.Diagnostics) {
	if dsmfilestation.Within(newPath, oldPath) {
		diags.AddAttributeError(tfpath.Root("path"), "Cannot move a folder into itself",
			fmt.Sprintf("%q lies inside %q, which cannot be moved into itself.", newPath, oldPath))
	}
}

// moveLimits describes, for the path attribute of a folder, file or image
// (kind), what a move leaves to the user; anew is what a create makes in the
// object's place. It feeds descriptions only.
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

// unixTime formats Unix seconds as RFC 3339 in UTC.
func unixTime(s int64) string {
	return time.Unix(s, 0).UTC().Format(time.RFC3339)
}

// timeValue is unixTime for a value DSM may not have reported.
func timeValue(s *int64) types.String {
	if s == nil {
		return types.StringNull()
	}

	return types.StringValue(unixTime(*s))
}

// planned returns an attribute's planned value, or the observed one when the
// plan has it unknown. An update returns what it planned for what DSM
// decides, such as a size or a time: without a refresh, the plan carries
// state's values, and a change made in DSM since is the next refresh's to
// record.
func planned[T interface{ IsUnknown() bool }](plan, observed T) T {
	if plan.IsUnknown() {
		return observed
	}

	return plan
}
