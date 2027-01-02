package dsm_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/accountpolicy"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/acl"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/configbackup"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/ddns"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/delegation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/indexing"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/network"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/nfsprivilege"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/power"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/resourcemonitor"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/snmp"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/speedlimit"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/support"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/systeminfo"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/terminal"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/universalsearch"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/upgrade"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/webdsm"
)

// methods are every family's method descriptors, by package.
var methods = map[string][]client.Method{
	"accountpolicy":       accountpolicy.Methods,
	"acl":                 acl.Methods,
	"appportal":           appportal.Methods,
	"apppriv":             apppriv.Methods,
	"certificate":         certificate.Methods,
	"configbackup":        configbackup.Methods,
	"container":           container.Methods,
	"ddns":                ddns.Methods,
	"delegation":          delegation.Methods,
	"fileservice":         fileservice.Methods,
	"filestation":         filestation.Methods,
	"group":               group.Methods,
	"indexing":            indexing.Methods,
	"iscsi":               iscsi.Methods,
	"network":             network.Methods,
	"nfsprivilege":        nfsprivilege.Methods,
	"notification":        notification.Methods,
	"pkgcenter":           pkgcenter.Methods,
	"power":               power.Methods,
	"quota":               quota.Methods,
	"region":              region.Methods,
	"resourcemonitor":     resourcemonitor.Methods,
	"security":            security.Methods,
	"share":               share.Methods,
	"snmp":                snmp.Methods,
	"speedlimit":          speedlimit.Methods,
	"storage":             storage.Methods,
	"support":             support.Methods,
	"surveillancestation": surveillancestation.Methods,
	"systeminfo":          systeminfo.Methods,
	"task":                task.Methods,
	"terminal":            terminal.Methods,
	"universalsearch":     universalsearch.Methods,
	"upgrade":             upgrade.Methods,
	"user":                user.Methods,
	"webdsm":              webdsm.Methods,
}

// Every family lists every method it declares, and each descriptor can work: it
// has a version to call and, for a write to an object, names that object to the
// write guard, which otherwise refuses it in acceptance runs only.
func TestMethodDescriptors(t *testing.T) {
	t.Parallel()

	declared, err := filepath.Glob(filepath.Join("*", "methods.go"))
	if err != nil {
		t.Fatal(err)
	}

	if len(declared) != len(methods) {
		t.Errorf("%d families declare methods, and this test lists %d", len(declared), len(methods))
	}

	for _, file := range declared {
		family := filepath.Base(filepath.Dir(file))

		// fileservice builds more from its tables.
		if got, want := len(methods[family]), declaredMethods(t, family); got < want {
			t.Errorf("%s: Methods holds %d of the %d methods the package declares", family, got, want)
		}

		for _, m := range methods[family] {
			name := m.API + "." + m.Name

			if m.API == "" || m.Name == "" || len(m.Versions) == 0 {
				t.Errorf("%s: %s lacks an API, a name or a version", family, name)
			}

			identifies := func(c client.Check) bool { return !c.Optional && c.Is != client.IsLeaf }
			if m.Kind == client.KindWrite && !m.Settings && !slices.ContainsFunc(m.Checks, identifies) {
				t.Errorf("%s: the write %s has no check that names the object it changes, so the write guard refuses it", family, name)
			}
		}
	}
}

// declaredMethods counts the package's variables named Method<something>.
func declaredMethods(t *testing.T, family string) int {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(family, "*.go"))
	if err != nil {
		t.Fatal(err)
	}

	n := 0

	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}

		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}

		for _, decl := range parsed.Decls {
			vars, ok := decl.(*ast.GenDecl)
			if !ok || vars.Tok != token.VAR {
				continue
			}

			for _, spec := range vars.Specs {
				for _, name := range spec.(*ast.ValueSpec).Names {
					if strings.HasPrefix(name.Name, "Method") && name.Name != "Methods" {
						n++
					}
				}
			}
		}
	}

	return n
}
