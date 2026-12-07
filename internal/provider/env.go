package provider

import (
	"context"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Environment variables, prefixed with the provider's name. The password is
// read only from the environment or a file, never from configuration, so it
// cannot reach a saved plan.
const (
	EnvEndpoint           = "SYNOLOGY_ENDPOINT"
	EnvUsername           = "SYNOLOGY_USERNAME"
	EnvPassword           = "SYNOLOGY_PASSWORD"      //nolint:gosec // A variable's name, not a credential.
	EnvPasswordFile       = "SYNOLOGY_PASSWORD_FILE" //nolint:gosec // A variable's name, not a credential.
	EnvCAFile             = "SYNOLOGY_CA_FILE"
	EnvInsecureSkipVerify = "SYNOLOGY_INSECURE_SKIP_VERIFY"
	EnvTimeout            = "SYNOLOGY_TIMEOUT"
	EnvRecordShapes       = "SYNOLOGY_RECORD_SHAPES"

	// EnvAllowScriptTasks and EnvAllowRootTasks are the execution opt-ins:
	// managing and running tasks that execute scripts on DSM, and such tasks
	// owned by root.
	EnvAllowScriptTasks = "SYNOLOGY_ALLOW_SCRIPT_TASKS"
	EnvAllowRootTasks   = "SYNOLOGY_ALLOW_ROOT_TASKS"

	// EnvAllowNASRebind binds resources bound to another NAS to the one the
	// endpoint reaches, instead of refusing them.
	EnvAllowNASRebind = "SYNOLOGY_ALLOW_NAS_REBIND"

	// EnvAccWritePrefix makes the client refuse, before sending, every write
	// to an object whose name lacks this prefix. Acceptance tests set it.
	EnvAccWritePrefix = "SYNOLOGY_ACC_WRITE_PREFIX"

	// EnvAccWriteSettings, set to 1 with EnvAccWritePrefix, also lets the
	// client write settings DSM keeps once, which name no object the prefix
	// could check. Only a test DSM should have it.
	EnvAccWriteSettings = "SYNOLOGY_ACC_WRITE_SETTINGS"

	// EnvAccWriteAllow, with EnvAccWritePrefix, lists by class the names of
	// objects writes may touch although they cannot carry the prefix, such
	// as images and packages: image=busybox,hello-world;package=PDFViewer.
	EnvAccWriteAllow = "SYNOLOGY_ACC_WRITE_ALLOW"
)

// credentialsHint ends the error for a call that needs a session when no
// credentials are set.
const credentialsHint = "set username or " + EnvUsername + ", and " + EnvPassword + " or " + EnvPasswordFile

// Env looks up an environment variable.
type Env func(name string) (string, bool)

func (e Env) get(name string) string {
	v, _ := e(name)

	return v
}

// ClientConfigFromEnv builds the client configuration the provider uses with
// an empty provider block: everything from env.
func ClientConfigFromEnv(env Env) (client.Config, error) {
	return clientConfig(synologyProviderModel{}, env, "test")
}

// clientConfig merges the provider block with env: a configured attribute
// wins over its variable.
func clientConfig(config synologyProviderModel, env Env, version string) (client.Config, error) {
	insecure, err := boolOrEnv(config.InsecureSkipVerify, env, EnvInsecureSkipVerify)
	if err != nil {
		return client.Config{}, err
	}

	timeout := client.DefaultTimeout
	if raw := stringOrEnv(config.Timeout, env, EnvTimeout); raw != "" {
		if timeout, err = parseTimeout(raw); err != nil {
			return client.Config{}, err
		}
	}

	password, err := readPassword(env)
	if err != nil {
		return client.Config{}, err
	}

	allow, err := parseWriteAllow(env.get(EnvAccWriteAllow))
	if err != nil {
		return client.Config{}, err
	}

	return client.Config{
		Endpoint:           stringOrEnv(config.Endpoint, env, EnvEndpoint),
		Username:           stringOrEnv(config.Username, env, EnvUsername),
		Password:           password,
		CAFile:             stringOrEnv(config.CAFile, env, EnvCAFile),
		InsecureSkipVerify: insecure,
		TLSSPKISHA256:      pinsOrEnv(config.TLSSPKISHA256, env),
		Timeout:            timeout,
		UserAgent:          "terraform-provider-synology/" + version,
		ShapeDir:           env.get(EnvRecordShapes),
		WritePrefix:        env.get(EnvAccWritePrefix),
		WriteSettings:      env.get(EnvAccWriteSettings) == "1",
		WriteAllow:         allow,
		CredentialsHint:    credentialsHint,
		Log: func(ctx context.Context, msg string, fields map[string]any) {
			tflog.SubsystemDebug(tflog.NewSubsystem(ctx, "dsm"), "dsm", msg, fields)
		},
	}, nil
}

// writeAllowClass is the shape of an allow-list class name.
var writeAllowClass = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// parseWriteAllow reads SYNOLOGY_ACC_WRITE_ALLOW: classes separated by ";",
// each "class=name,name". Spaces around names are trimmed; an empty value
// allows nothing.
func parseWriteAllow(raw string) (map[string][]string, error) {
	allow := map[string][]string{}

	for _, entry := range strings.Split(raw, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}

		class, list, ok := strings.Cut(entry, "=")
		class = strings.TrimSpace(class)

		if !ok || !writeAllowClass.MatchString(class) {
			return nil, &client.ConfigError{What: EnvAccWriteAllow + " must look like image=busybox,hello-world;package=PDFViewer"}
		}

		for _, name := range strings.Split(list, ",") {
			if name = strings.TrimSpace(name); name != "" {
				allow[class] = append(allow[class], name)
			}
		}
	}

	return allow, nil
}

// readPassword reads SYNOLOGY_PASSWORD or the file named in
// SYNOLOGY_PASSWORD_FILE. Messages name the variables and the file path, never
// the content.
func readPassword(env Env) (client.Secret, error) {
	plain := env.get(EnvPassword)
	file := env.get(EnvPasswordFile)

	problem := func(what string) error {
		return &client.ConfigError{What: what}
	}

	if plain != "" && file != "" {
		return client.Secret{}, problem("both " + EnvPassword + " and " + EnvPasswordFile + " are set; set one")
	}

	if file == "" {
		return client.NewSecret(plain), nil
	}

	info, err := os.Stat(file)
	if err != nil {
		return client.Secret{}, problem(EnvPasswordFile + " names " + file + ", which cannot be read")
	}

	// Windows permissions are ACLs; the check applies where mode bits mean
	// something.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return client.Secret{}, problem(EnvPasswordFile + " names " + file + ", which group or others can read; restrict it to its owner (chmod 600)")
	}

	content, err := os.ReadFile(file) //nolint:gosec // Reading the password file the operator names is the point.
	if err != nil {
		return client.Secret{}, problem(EnvPasswordFile + " names " + file + ", which cannot be read")
	}

	password := strings.TrimRight(string(content), "\r\n")
	if password == "" {
		return client.Secret{}, problem(EnvPasswordFile + " names " + file + ", which is empty")
	}

	return client.NewSecret(password), nil
}

// optIns reads the execution opt-ins: a configured attribute wins over its
// variable.
func optIns(config synologyProviderModel, env Env) (scripts, root bool, err error) {
	if scripts, err = boolOrEnv(config.AllowScriptTasks, env, EnvAllowScriptTasks); err != nil {
		return false, false, err
	}

	if root, err = boolOrEnv(config.AllowRootTasks, env, EnvAllowRootTasks); err != nil {
		return false, false, err
	}

	return scripts, root, nil
}

func stringOrEnv(v types.String, env Env, name string) string {
	if !v.IsNull() {
		return v.ValueString()
	}

	return env.get(name)
}

func boolOrEnv(v types.Bool, env Env, name string) (bool, error) {
	if !v.IsNull() {
		return v.ValueBool(), nil
	}

	raw := env.get(name)
	if raw == "" {
		return false, nil
	}

	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false, &client.ConfigError{What: name + "=" + strconv.Quote(raw) + " is not a boolean"}
	}

	return parsed, nil
}
