package kit

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// The checks of one value's shape. As a validator in a schema where the
// attribute is declared there, as a Check function where a settings engine or
// ValidateConfig holds the value; both word the problem the same way.

func mustBeOneOf(allowed []string) string {
	quoted := make([]string, 0, len(allowed))
	for _, a := range allowed {
		quoted = append(quoted, strconv.Quote(a))
	}

	return "must be one of " + strings.Join(quoted, ", ")
}

func mustBeBetween(lo, hi int64) string { return fmt.Sprintf("must be between %d and %d", lo, hi) }

// CheckOneOf adds an attribute error when v is set and not one of allowed.
func CheckOneOf(diags *diag.Diagnostics, at path.Path, v *string, allowed ...string) {
	if v != nil && !slices.Contains(allowed, *v) {
		diags.AddAttributeError(at, "Invalid "+at.String(), fmt.Sprintf("%s %s; got %q.", at, mustBeOneOf(allowed), *v))
	}
}

// CheckBetween adds an attribute error when v is set and not in [lo, hi].
func CheckBetween(diags *diag.Diagnostics, at path.Path, v *int64, lo, hi int64) {
	if v != nil && (*v < lo || *v > hi) {
		diags.AddAttributeError(at, "Invalid "+at.String(), fmt.Sprintf("%s %s; got %d.", at, mustBeBetween(lo, hi), *v))
	}
}

// OneOf is a validator: the string must be one of these.
type OneOf []string

// Description implements validator.Describer.
func (v OneOf) Description(context.Context) string { return mustBeOneOf(v) }

// MarkdownDescription implements validator.Describer.
func (v OneOf) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

// ValidateString implements validator.String.
func (v OneOf) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	CheckOneOf(&resp.Diagnostics, req.Path, StringPtr(req.ConfigValue), v...)
}

// Between is a validator: the integer must lie in [min, max].
type Between [2]int64

// Description implements validator.Describer.
func (v Between) Description(context.Context) string { return mustBeBetween(v[0], v[1]) }

// MarkdownDescription implements validator.Describer.
func (v Between) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

// ValidateInt64 implements validator.Int64.
func (v Between) ValidateInt64(_ context.Context, req validator.Int64Request, resp *validator.Int64Response) {
	CheckBetween(&resp.Diagnostics, req.Path, Int64Ptr(req.ConfigValue), v[0], v[1])
}

// NotEmpty is a validator: the string must not be empty.
type NotEmpty struct{}

// Description implements validator.Describer.
func (v NotEmpty) Description(context.Context) string { return "must not be empty" }

// MarkdownDescription implements validator.Describer.
func (v NotEmpty) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

// ValidateString implements validator.String.
func (v NotEmpty) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if Known(req.ConfigValue) && req.ConfigValue.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+req.Path.String(), fmt.Sprintf("%s %s.", req.Path, v.Description(ctx)))
	}
}
