package provider

import (
	"context"
	"io"
	"os"
	"regexp"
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

	// EnvTLSSPKISHA256 holds certificate pins, comma-separated.
	EnvTLSSPKISHA256 = "SYNOLOGY_TLS_SPKI_SHA256"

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

// ClientConfigFromEnv builds the client configuration a provider at version uses
// with an empty provider block: everything from env. The acceptance harness
// builds its own client with it, the way the provider under test builds its.
func ClientConfigFromEnv(env Env, version string) (client.Config, error) {
	return clientConfig(synologyProviderModel{}, env, version)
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

	// Set but empty, as from a variable a script left unset, would turn the
	// write guard off when it was meant to be on.
	writePrefix, set := env(EnvAccWritePrefix)
	if set && writePrefix == "" {
		return client.Config{}, &client.ConfigError{What: EnvAccWritePrefix + " is set but empty, which would turn the write guard off; give it a prefix or unset it"}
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
		WritePrefix:        writePrefix,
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

	content, why := readSmallFile(file)
	if why != "" {
		return client.Secret{}, problem(EnvPasswordFile + " names " + file + ", which " + why)
	}

	// Some editors on Windows start a UTF-8 file with a byte order mark.
	password := strings.TrimRight(strings.TrimPrefix(string(content), "\ufeff"), "\r\n")

	switch {
	case password == "":
		return client.Secret{}, problem(EnvPasswordFile + " names " + file + ", which is empty")
	case strings.ContainsRune(password, 0):
		return client.Secret{}, problem(EnvPasswordFile + " names " + file + ", which holds a NUL byte; save it as plain UTF-8 text, not UTF-16")
	}

	return client.NewSecret(password), nil
}

// maxPasswordFile is far more than any password DSM takes.
const maxPasswordFile = 4 << 10

// readSmallFile returns the content of the regular file at path, or why it
// cannot be used. A pipe or a device is not opened: opening one may wait for a
// writer, and reading one may never end.
func readSmallFile(path string) (content []byte, why string) {
	const unreadable = "cannot be read"

	info, err := os.Stat(path)
	if err != nil {
		return nil, unreadable
	}

	if !info.Mode().IsRegular() {
		return nil, unreadable + ": it is not a regular file"
	}

	f, err := os.Open(path) //nolint:gosec // Reading the file the operator names is the point.
	if err != nil {
		return nil, unreadable
	}
	defer func() { _ = f.Close() }()

	content, err = io.ReadAll(io.LimitReader(f, maxPasswordFile+1))
	if err != nil {
		return nil, unreadable
	}

	if len(content) > maxPasswordFile {
		return nil, "is larger than " + strconv.Itoa(maxPasswordFile) + " bytes; it must hold the password only"
	}

	return content, ""
}

// stringOrEnv returns the attribute, or the variable when the attribute is null
// or empty: a module that passes on a variable defaulting to "" sets nothing.
func stringOrEnv(v types.String, env Env, name string) string {
	if hasValue(v) {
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
