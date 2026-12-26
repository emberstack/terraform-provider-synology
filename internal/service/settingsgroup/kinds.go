package settingsgroup

import (
	"cmp"
	"context"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Kind is the type of a setting's attribute.
type Kind int

// Bool, Int and String hold one value; StringSet and IntSet hold a set.
const (
	Bool Kind = iota + 1
	Int
	String
	StringSet
	IntSet
)

// getter reads one attribute of a configuration, plan or state into target.
type getter func(ctx context.Context, p path.Path, target any) diag.Diagnostics

// kindSpec is everything the engine knows of one Kind.
type kindSpec struct {
	attribute func(description string) schema.Attribute
	unknown   attr.Value
	// read reads the attribute at p with get.
	read func(ctx context.Context, get getter, p path.Path) (attr.Value, diag.Diagnostics)
	// toGo turns a known attribute value into the one Values holds.
	toGo func(ctx context.Context, v attr.Value) (any, diag.Diagnostics)
	// toAttr turns the value Values holds into the attribute's; one of
	// another type, nil included, becomes null.
	toAttr func(ctx context.Context, v any) (attr.Value, diag.Diagnostics)
}

var kinds = map[Kind]kindSpec{
	Bool: scalarKind(types.BoolNull(), types.BoolUnknown(), types.Bool.ValueBool, types.BoolValue,
		func(description string) schema.Attribute {
			return schema.BoolAttribute{Description: description, Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{kit.KeepUnset()}}
		}),
	Int: scalarKind(types.Int64Null(), types.Int64Unknown(), types.Int64.ValueInt64, types.Int64Value,
		func(description string) schema.Attribute {
			return schema.Int64Attribute{Description: description, Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{kit.KeepUnset()}}
		}),
	String: scalarKind(types.StringNull(), types.StringUnknown(), types.String.ValueString, types.StringValue,
		func(description string) schema.Attribute {
			return schema.StringAttribute{Description: description, Optional: true, Computed: true, PlanModifiers: []planmodifier.String{kit.KeepUnset()}}
		}),
	StringSet: setKind[string](types.StringType),
	IntSet:    setKind[int64](types.Int64Type),
}

// scalarKind is a kind with one value: A is the attribute's type and G the
// Go type Values holds.
func scalarKind[A attr.Value, G any](null, unknown A, toGo func(A) G, toAttr func(G) A, attribute func(string) schema.Attribute) kindSpec {
	return kindSpec{
		attribute: attribute,
		unknown:   unknown,
		read:      readAs[A],
		toGo: func(_ context.Context, v attr.Value) (any, diag.Diagnostics) {
			a, _ := v.(A)
			return toGo(a), nil
		},
		toAttr: func(_ context.Context, v any) (attr.Value, diag.Diagnostics) {
			g, ok := v.(G)
			if !ok {
				return null, nil
			}

			return toAttr(g), nil
		},
	}
}

// setKind is a set of elem, which Values holds as a sorted []G.
func setKind[G cmp.Ordered](elem attr.Type) kindSpec {
	return kindSpec{
		attribute: func(description string) schema.Attribute {
			return schema.SetAttribute{Description: description, ElementType: elem, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{kit.KeepUnset()}}
		},
		unknown: types.SetUnknown(elem),
		read:    readAs[types.Set],
		toGo: func(ctx context.Context, v attr.Value) (any, diag.Diagnostics) {
			set, _ := v.(types.Set)
			items := []G{}
			diags := set.ElementsAs(ctx, &items, false)
			slices.Sort(items)

			return items, diags
		},
		toAttr: func(ctx context.Context, v any) (attr.Value, diag.Diagnostics) {
			items, ok := v.([]G)
			if !ok {
				return types.SetNull(elem), nil
			}

			return types.SetValueFrom(ctx, elem, items)
		},
	}
}

func readAs[A attr.Value](ctx context.Context, get getter, p path.Path) (attr.Value, diag.Diagnostics) {
	var v A

	diags := get(ctx, p, &v)

	return v, diags
}

// known reports whether v is set and known, every element of a set included.
func known(v attr.Value) bool {
	if !kit.Known(v) {
		return false
	}

	set, ok := v.(types.Set)

	return !ok || !slices.ContainsFunc(set.Elements(), attr.Value.IsUnknown)
}
