package filestation

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ datasource.DataSourceWithConfigure      = (*fileStationPathDataSource)(nil)
	_ datasource.DataSourceWithValidateConfig = (*fileStationPathDataSource)(nil)
)

// defaultWait is how long wait_for_exists, an MD5 and a folder count may
// take when wait_timeout is not set.
const defaultWait = 5 * time.Minute

// writeProbeName is the file name the writability check asks about. Nothing
// is written: DSM's pre-check only answers whether it could be.
const writeProbeName = ".terraform-provider-synology-write-check"

// NewFileStationPathDataSource returns the synology_filestation_path data
// source.
func NewFileStationPathDataSource() datasource.DataSource {
	return &fileStationPathDataSource{}
}

type fileStationPathDataSource struct {
	data *kit.ProviderData
}

type fileStationPathDataSourceModel struct {
	Path              types.String `tfsdk:"path"`
	WaitForExists     types.Bool   `tfsdk:"wait_for_exists"`
	WaitTimeout       types.String `tfsdk:"wait_timeout"`
	ComputeMD5        types.Bool   `tfsdk:"compute_md5"`
	ComputeFolderSize types.Bool   `tfsdk:"compute_folder_size"`
	CheckWritable     types.Bool   `tfsdk:"check_writable"`
	Exists            types.Bool   `tfsdk:"exists"`
	IsDir             types.Bool   `tfsdk:"is_dir"`
	RealPath          types.String `tfsdk:"real_path"`
	Size              types.Int64  `tfsdk:"size"`
	Owner             types.String `tfsdk:"owner"`
	Group             types.String `tfsdk:"group"`
	UID               types.Int64  `tfsdk:"uid"`
	GID               types.Int64  `tfsdk:"gid"`
	PosixMode         types.String `tfsdk:"posix_mode"`
	ACLMode           types.Bool   `tfsdk:"acl_mode"`
	ModifiedTime      types.String `tfsdk:"modified_time"`
	ChangedTime       types.String `tfsdk:"changed_time"`
	AccessedTime      types.String `tfsdk:"accessed_time"`
	CreatedTime       types.String `tfsdk:"created_time"`
	MountPointType    types.String `tfsdk:"mount_point_type"`
	MD5               types.String `tfsdk:"md5"`
	FolderSize        types.Int64  `tfsdk:"folder_size"`
	FileCount         types.Int64  `tfsdk:"file_count"`
	FolderCount       types.Int64  `tfsdk:"folder_count"`
	Writable          types.Bool   `tfsdk:"writable"`
}

func (d *fileStationPathDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_filestation_path"
}

func (d *fileStationPathDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	computedString := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{Description: desc, Computed: true}
	}

	computedInt := func(desc string) schema.Int64Attribute {
		return schema.Int64Attribute{Description: desc, Computed: true}
	}

	resp.Schema = schema.Schema{
		Description: "A file or folder in File Station: whether it exists, what it is, its owner, mode and times, and on request " +
			"its MD5 digest, the size of a folder's content, and whether the provider's account may write to it. A missing path " +
			"reads `exists = false` with every other attribute null, so a configuration can branch on it; a path under a shared " +
			"folder that is missing or unmounted reads as missing too. With `wait_for_exists`, reading waits until the path " +
			"appears. Nothing is written to DSM.",
		Attributes: map[string]schema.Attribute{
			"path": schema.StringAttribute{
				Description: "Path to read, starting with its shared folder, such as `/docker/app/config.yaml`; a shared folder itself, such as `/docker`, is allowed.",
				Required:    true,
			},
			"wait_for_exists": schema.BoolAttribute{
				Description: "Wait until the path exists, reading every 2 s and then less often, up to `wait_timeout`; reading fails when it does not appear in time.",
				Optional:    true,
			},
			"wait_timeout": schema.StringAttribute{
				Description: "How long `wait_for_exists`, `compute_md5` and `compute_folder_size` may each take, as a Go duration such as `90s` or `10m`. Defaults to `5m`.",
				Optional:    true,
			},
			"compute_md5": schema.BoolAttribute{
				Description: "Compute `md5` for a file: DSM reads the whole file, which loads the NAS for a large one.",
				Optional:    true,
			},
			"compute_folder_size": schema.BoolAttribute{
				Description: "Compute `folder_size`, `file_count` and `folder_count` for a folder: DSM walks the whole tree below it.",
				Optional:    true,
			},
			"check_writable": schema.BoolAttribute{
				Description: "Compute `writable` with DSM's upload pre-check, which writes nothing.",
				Optional:    true,
			},
			"exists":     schema.BoolAttribute{Description: "Whether DSM has the path.", Computed: true},
			"is_dir":     schema.BoolAttribute{Description: "Whether the path is a folder.", Computed: true},
			"real_path":  computedString("The path on its volume, such as `/volume1/docker/app/config.yaml`."),
			"size":       computedInt("A file's size in bytes; null for a folder, whose own size says nothing about its content (see `compute_folder_size`)."),
			"owner":      computedString("The owning user's name."),
			"group":      computedString("The owning group's name."),
			"uid":        computedInt("The owning user's UID."),
			"gid":        computedInt("The owning group's GID."),
			"posix_mode": computedString("The POSIX mode in octal digits, such as `755`, as DSM reports it."),
			"acl_mode": schema.BoolAttribute{
				Description: "Whether the path's permissions are Windows ACLs rather than the POSIX mode.",
				Computed:    true,
			},
			"modified_time":    computedString("When the content last changed, in RFC 3339 UTC."),
			"changed_time":     computedString("When the metadata last changed, in RFC 3339 UTC."),
			"accessed_time":    computedString("When the path was last read, in RFC 3339 UTC."),
			"created_time":     computedString("When the path was created, in RFC 3339 UTC."),
			"mount_point_type": computedString("Empty for an ordinary path; `iso` or the remote protocol for a mount point."),
			"md5":              computedString("Lowercase hex MD5 digest of a file, with `compute_md5`; otherwise null."),
			"folder_size":      computedInt("Total bytes of the files below a folder, with `compute_folder_size`; otherwise null."),
			"file_count":       computedInt("How many files lie below a folder, at any depth, with `compute_folder_size`; otherwise null."),
			"folder_count":     computedInt("How many folders lie below a folder, at any depth and not counting itself, with `compute_folder_size`; otherwise null."),
			"writable": schema.BoolAttribute{
				Description: "With `check_writable`: for a folder, whether the provider's account may create a file in it; for a file, " +
					"whether it may overwrite it. False inside a read-only mount such as an ISO image. Otherwise null.",
				Computed: true,
			},
		},
	}
}

func (d *fileStationPathDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *fileStationPathDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var config fileStationPathDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !config.Path.IsNull() && !config.Path.IsUnknown() {
		if why := client.CheckNASPath(config.Path.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid path", "path "+why+".")
		}
	}

	if !config.WaitTimeout.IsNull() && !config.WaitTimeout.IsUnknown() {
		if dur, err := time.ParseDuration(config.WaitTimeout.ValueString()); err != nil || dur <= 0 {
			resp.Diagnostics.AddAttributeError(path.Root("wait_timeout"), "Invalid wait_timeout", "wait_timeout must be a positive Go duration, such as 90s or 10m.")
		}
	}
}

func (d *fileStationPathDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m fileStationPathDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := d.data.Client
	p := m.Path.ValueString()

	wait := defaultWait
	if !m.WaitTimeout.IsNull() {
		wait, _ = time.ParseDuration(m.WaitTimeout.ValueString())
	}

	e, found, err := dsmfilestation.Stat(ctx, c, p)
	if err == nil && !found && m.WaitForExists.ValueBool() {
		e, found, err = d.waitFor(ctx, c, p, wait)
	}

	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM path", err)
		return
	}

	if !found && m.WaitForExists.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "Path did not appear",
			fmt.Sprintf("DSM did not show %q within %s.", p, wait))

		return
	}

	m.Exists = types.BoolValue(found)

	if found {
		d.fill(ctx, c, &m, e, wait, &resp.Diagnostics)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}

// waitFor reads p every 2 s, then less often up to every 10 s, until it
// exists or wait runs out.
func (d *fileStationPathDataSource) waitFor(ctx context.Context, c *client.Client, p string, wait time.Duration) (dsmfilestation.Entry, bool, error) {
	deadline := time.Now().Add(wait)

	pause := 2 * time.Second

	for {
		if time.Now().Add(pause).After(deadline) {
			return dsmfilestation.Entry{}, false, nil
		}

		select {
		case <-ctx.Done():
			return dsmfilestation.Entry{}, false, kit.Problemf("stopped waiting for %q to appear: %s", p, ctx.Err())
		case <-time.After(pause):
		}

		e, found, err := dsmfilestation.Stat(ctx, c, p)
		if err != nil && !client.Transient(err) {
			return e, found, err
		}

		if found {
			return e, true, nil
		}

		pause = min(pause*3/2, 10*time.Second)
	}
}

// fill sets the attributes of the entry e DSM showed, and computes what was
// asked for.
func (d *fileStationPathDataSource) fill(ctx context.Context, c *client.Client, m *fileStationPathDataSourceModel, e dsmfilestation.Entry, wait time.Duration, diags *diag.Diagnostics) {
	m.IsDir = types.BoolValue(e.IsDir)
	m.RealPath = types.StringValue(e.RealPath)
	m.Owner, m.Group = types.StringPointerValue(e.Owner), types.StringPointerValue(e.Group)
	m.UID, m.GID = types.Int64PointerValue(e.UID), types.Int64PointerValue(e.GID)
	m.ACLMode = types.BoolPointerValue(e.ACLMode)
	m.ModifiedTime, m.ChangedTime = timeValue(e.MTime), timeValue(e.CTime)
	m.AccessedTime, m.CreatedTime = timeValue(e.ATime), timeValue(e.CrTime)
	m.MountPointType = types.StringPointerValue(e.MountPointType)

	if e.Posix != nil {
		m.PosixMode = types.StringValue(fmt.Sprintf("%d", *e.Posix))
	}

	if !e.IsDir {
		m.Size = types.Int64PointerValue(e.Size)
	}

	if m.ComputeMD5.ValueBool() {
		if e.IsDir {
			diags.AddAttributeError(path.Root("compute_md5"), "Not a file", fmt.Sprintf("%q is a folder; compute_md5 applies to files.", e.Path))
			return
		}

		sum, err := dsmfilestation.MD5(ctx, c, e.Path, wait)
		if err != nil {
			kit.AddError(diags, "Computing the MD5 digest on DSM", err)
			return
		}

		m.MD5 = types.StringValue(sum)
	}

	if m.ComputeFolderSize.ValueBool() {
		if !e.IsDir {
			diags.AddAttributeError(path.Root("compute_folder_size"), "Not a folder", fmt.Sprintf("%q is a file; compute_folder_size applies to folders.", e.Path))
			return
		}

		size, err := dsmfilestation.FolderSize(ctx, c, e.Path, wait)
		if err != nil {
			kit.AddError(diags, "Counting the folder on DSM", err)
			return
		}

		m.FolderSize, m.FileCount, m.FolderCount = types.Int64Value(size.Bytes), types.Int64Value(size.Files), types.Int64Value(size.Folders)
	}

	if m.CheckWritable.ValueBool() {
		folder, name, overwrite := e.Path, writeProbeName, false
		if !e.IsDir {
			folder, name = dsmfilestation.Split(e.Path)
			overwrite = true
		}

		ok, err := dsmfilestation.CanWrite(ctx, c, folder, name, overwrite)
		if err != nil {
			kit.AddError(diags, "Checking whether DSM allows writing", err)
			return
		}

		m.Writable = types.BoolValue(ok)
	}
}
