package share

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// unmanaged returns s with the optional settings the configuration leaves out
// as the plan holds them. The update did not write them, and the plan took
// them from state, so state stays as planned; a change DSM made since shows
// at the next refresh.
func unmanaged(s dsmshare.Share, plan, config shareResourceModel) dsmshare.Share {
	for _, b := range []struct {
		config, plan types.Bool
		target       **bool
	}{
		{config.HideUnreadable, plan.HideUnreadable, &s.HideUnreadable},
		{config.CopyOnWrite, plan.CopyOnWrite, &s.CopyOnWrite},
		{config.Compression, plan.Compression, &s.Compression},
	} {
		if b.config.IsNull() && !b.plan.IsUnknown() {
			*b.target = b.plan.ValueBoolPointer()
		}
	}

	if config.QuotaMB.IsNull() && !plan.QuotaMB.IsUnknown() {
		s.QuotaMB = plan.QuotaMB.ValueInt64Pointer()
	}

	return s
}

// protected treats a null deletion_protection as true.
func protected(state shareResourceModel) bool {
	return state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool()
}

func protectionDetail(name string) string {
	return kit.ProtectionDetail("shared folder", name) + " Deleting a shared folder deletes everything in it."
}

// settingsFrom takes the settings from a plan. The optional ones are set
// only when the plan knows them: left out of the configuration on create,
// they are unknown and DSM's defaults apply.
func settingsFrom(m shareResourceModel) dsmshare.Settings {
	return dsmshare.Settings{
		Volume:              m.Volume.ValueString(),
		Description:         m.Description.ValueString(),
		Hidden:              m.Hidden.ValueBool(),
		RecycleBin:          m.RecycleBin.ValueBool(),
		RecycleBinAdminOnly: m.RecycleBinAdminOnly.ValueBool(),
		HideUnreadable:      kit.BoolPtr(m.HideUnreadable),
		CopyOnWrite:         kit.BoolPtr(m.CopyOnWrite),
		Compression:         kit.BoolPtr(m.Compression),
		QuotaMB:             kit.Int64Ptr(m.QuotaMB),
	}
}

// trimUnchanged leaves out of an update the optional settings DSM already shows.
// A btrfs setting DSM does not report, as it may not on another file system, is
// off already.
func trimUnchanged(s dsmshare.Settings, current dsmshare.Share) dsmshare.Settings {
	if s.HideUnreadable != nil && current.HideUnreadable != nil && *s.HideUnreadable == *current.HideUnreadable {
		s.HideUnreadable = nil
	}

	if s.CopyOnWrite != nil && *s.CopyOnWrite == (current.CopyOnWrite != nil && *current.CopyOnWrite) {
		s.CopyOnWrite = nil
	}

	if s.Compression != nil && *s.Compression == (current.Compression != nil && *current.Compression) {
		s.Compression = nil
	}

	have := int64(0)
	if current.QuotaMB != nil {
		have = *current.QuotaMB
	}

	if s.QuotaMB != nil && *s.QuotaMB == have {
		s.QuotaMB = nil
	}

	return s
}

// changedBool reports a configured value that state does not hold.
func changedBool(config, state types.Bool) bool {
	return kit.Known(config) && !config.Equal(state)
}

func changedInt(config, state types.Int64) bool {
	return kit.Known(config) && !config.Equal(state)
}

// replaced reports whether DSM's shared folder carries a different UUID from
// the one in state: same name, different folder.
func replaced(state shareResourceModel, s dsmshare.Share) bool {
	return kit.Known(state.UUID) && *s.UUID != state.UUID.ValueString()
}

func replacedDetail(state shareResourceModel, s dsmshare.Share) string {
	return kit.ReplacedDetail("shared folder", state.Name.ValueString(), "UUID", *s.UUID, state.UUID.ValueString())
}

// setShareState writes the observed shared folder to state and identity, with
// the protection Terraform tracks itself. dsmshare.Find only returns a shared
// folder with its name and UUID. The protection and the timeouts come from base,
// a plan or the prior state, and so does a btrfs setting that is off there and
// that DSM does not report, as it may not on another file system.
func setShareState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, s dsmshare.Share, base shareResourceModel, diags *diag.Diagnostics) {
	str := func(p *string) types.String {
		if p == nil {
			return types.StringValue("")
		}

		return types.StringValue(*p)
	}

	btrfs := func(p *bool, configured types.Bool) types.Bool {
		if p == nil && kit.Known(configured) && !configured.ValueBool() {
			return configured
		}

		return types.BoolPointerValue(p)
	}

	quota := types.Int64PointerValue(s.QuotaMB)
	if s.QuotaMB == nil && kit.Known(base.QuotaMB) && base.QuotaMB.ValueInt64() == 0 {
		quota = base.QuotaMB
	}

	diags.Append(state.Set(ctx, shareResourceModel{
		ID:                  types.StringValue(*s.Name),
		Name:                types.StringValue(*s.Name),
		Volume:              types.StringPointerValue(s.Volume),
		Description:         str(s.Description),
		Hidden:              types.BoolPointerValue(s.Hidden),
		RecycleBin:          types.BoolPointerValue(s.RecycleBin),
		RecycleBinAdminOnly: types.BoolPointerValue(s.RecycleBinAdminOnly),
		DeletionProtection:  base.DeletionProtection,
		UUID:                types.StringValue(*s.UUID),
		HideUnreadable:      types.BoolPointerValue(s.HideUnreadable),
		CopyOnWrite:         btrfs(s.CopyOnWrite, base.CopyOnWrite),
		Compression:         btrfs(s.Compression, base.Compression),
		QuotaMB:             quota,
		Timeouts:            base.Timeouts,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, shareIdentityModel{Name: types.StringValue(*s.Name)})...)
	}
}
