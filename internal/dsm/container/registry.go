package container

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Registry is one registry entry of Container Manager (Registry >
// Settings). DSM keys entries by name, case-sensitively; it never returns
// the password.
type Registry struct {
	Name string
	URL  string
	// Username is nil for the built-in Docker Hub entry, which has none.
	Username *string
	// TrustSelfSigned is enable_trust_SSC: DSM accepts the registry's
	// self-signed certificate.
	TrustSelfSigned bool
	// Builtin marks the entries DSM ships (Docker Hub).
	Builtin bool
}

// RegistryList is every registry entry and the one Container Manager uses.
type RegistryList struct {
	Registries []Registry
	// Using is the name of the active registry, which image search and
	// pulls without a registry go to.
	Using string
}

// Find returns the entry named exactly name.
func (l RegistryList) Find(name string) (Registry, bool) {
	for _, r := range l.Registries {
		if r.Name == name {
			return r, true
		}
	}

	return Registry{}, false
}

// Registries returns every registry entry, in DSM's order, and the active
// one.
func Registries(ctx context.Context, c *client.Client) (RegistryList, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodRegistryGet, client.Params{"limit": -1, "offset": 0}, &data); err != nil {
		return RegistryList{}, err
	}

	items, err := dsm.DecodeList(MethodRegistryGet, data, "registries")
	if err != nil {
		return RegistryList{}, err
	}

	var top dsm.Object
	if err := json.Unmarshal(data, &top); err != nil {
		return RegistryList{}, unexpected(MethodRegistryGet, "the reply is not an object")
	}

	using := top.String("using")
	if using == nil {
		return RegistryList{}, unexpected(MethodRegistryGet, "the reply does not name the active registry")
	}

	list := RegistryList{Using: *using, Registries: make([]Registry, 0, len(items))}

	for _, o := range items {
		name, url := o.String("name"), o.String("url")
		if name == nil || *name == "" || url == nil {
			return RegistryList{}, unexpected(MethodRegistryGet, "a registry lacks its name or URL")
		}

		list.Registries = append(list.Registries, Registry{
			Name: *name, URL: *url, Username: o.String("username"),
			TrustSelfSigned: dsm.IsTrue(o.Bool("enable_trust_SSC")), Builtin: dsm.IsTrue(o.Bool("syno")),
		})
	}

	return list, nil
}

// RegistryNames returns every registry entry's name.
func RegistryNames(ctx context.Context, c *client.Client) ([]string, error) {
	list, err := Registries(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(list.Registries))
	for _, r := range list.Registries {
		names = append(names, r.Name)
	}

	return names, nil
}

// RegistrySpec is a registry entry as the provider writes it: always with
// mirrors off, so writing it to the Docker Hub entry, the one Container Manager
// offers mirrors for, would send them as off whatever they are.
type RegistrySpec struct {
	Name, URL, Username string
	TrustSelfSigned     bool
}

func (s RegistrySpec) params() client.Params {
	return client.Params{
		"name":                   s.Name,
		"url":                    s.URL,
		"username":               s.Username,
		"enable_trust_SSC":       s.TrustSelfSigned,
		"enable_registry_mirror": false,
		"mirror_urls":            []string{},
	}
}

// CreateRegistry creates a registry entry. DSM does not contact the
// registry. A name another entry has answers CodeRegistryFailed, a code DSM
// also gives for other refusals.
func CreateRegistry(ctx context.Context, c *client.Client, spec RegistrySpec, password client.Secret) error {
	p := spec.params()
	p["password"] = passwordParam(password)

	return c.Call(ctx, MethodRegistryCreate, p, nil)
}

// SetRegistry rewrites the entry named spec.Name. A zero password keeps the
// stored one: DSM, like its UI, takes an empty password to mean unchanged.
func SetRegistry(ctx context.Context, c *client.Client, spec RegistrySpec, password client.Secret) error {
	p := spec.params()
	p["oldname"] = spec.Name
	p["handle_mirror"] = false
	p["password"] = passwordParam(password)

	return c.Call(ctx, MethodRegistrySet, p, nil)
}

// DeleteRegistry deletes the entry named name.
func DeleteRegistry(ctx context.Context, c *client.Client, name string) error {
	return c.Call(ctx, MethodRegistryDelete, client.Params{"name": name}, nil)
}

func passwordParam(password client.Secret) any {
	if password.IsZero() {
		return ""
	}

	return password
}
