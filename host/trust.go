package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	mf "github.com/Telara-Labs/TAP-Runtime/contract/manifest"
)

// userConfigDir is where the runner keeps what a person has chosen. A test
// replaces it, so no test writes into a real user's configuration.
var userConfigDir = os.UserConfigDir

// packageDigest parses and hashes the same manifest bytes so the declarations
// shown for consent correspond to the digest being trusted.
func packageDigest(dir string) (digest string, m *mf.Manifest, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, "primitive.yaml"))
	if err != nil {
		return "", nil, err
	}
	m, err = mf.Parse(raw)
	if err != nil {
		return "", nil, err
	}
	script, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(m.Execution.Entrypoint)))
	if err != nil {
		return "", nil, err
	}
	return mf.RunDigestOf(raw, script), m, nil
}

// needsPackageTrust is true when the program can act outside the mediated MCP
// tool broker. A tool-only primitive has no local file, command, or fetch
// authority; each dispatched call is checked against its declared and
// server-annotated effect in callTool, where effectful calls need approval.
// Asking for a second, package-wide approval before that per-call gate is
// redundant and can fail on MCP clients that do not surface trust elicitations.
func needsPackageTrust(m *mf.Manifest) bool {
	return len(m.Tools) == 0 || len(m.Files) > 0 || len(m.Commands) > 0 || len(m.Fetch) > 0
}

// declares says in a few lines what a package may touch.
func declares(m *mf.Manifest) string {
	var lines []string
	for _, f := range m.Files {
		lines = append(lines, fmt.Sprintf("files: %s (%s)", f.Path, f.Access))
	}
	for _, f := range m.Fetch {
		methods := "GET"
		if len(f.Methods) > 0 {
			methods = strings.Join(f.Methods, ", ")
		}
		lines = append(lines, fmt.Sprintf("web: %s (%s)", f.Origin, methods))
	}
	for _, c := range m.Commands {
		lines = append(lines, fmt.Sprintf("program: %s %s (%s)", c.Command, strings.Join(c.Args, " "), c.Effect))
	}
	for _, t := range m.Tools {
		lines = append(lines, fmt.Sprintf("tool: %s (%s, %s)", t.Capability, t.Alias, t.Effect))
	}
	if len(lines) == 0 {
		return "it declares nothing: no files, web, programs or tools"
	}
	return strings.Join(lines, "\n")
}

// trustStore keeps the digests of the packages a person has agreed to run.
type trustStore struct {
	path string
	mu   sync.Mutex
}

func defaultTrustPath() string {
	dir, err := userConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "tap", "trusted.json")
}

type trusted struct {
	Name         string   `json:"name"`
	Path         string   `json:"path"`
	At           string   `json:"at"`
	FetchOrigins []string `json:"fetch_origins,omitempty"`
	// FetchGrants are read fetches the person approved in a prompt for this
	// digest, kept so a later run of the same version does not ask again
	// ("send GET requests to https://gitlab.com"). A new version asks anew.
	FetchGrants []string `json:"fetch_grants,omitempty"`
}

func (t *trustStore) load() map[string]trusted {
	all := map[string]trusted{}
	if t.path == "" {
		return all
	}
	if b, err := os.ReadFile(t.path); err == nil {
		json.Unmarshal(b, &all)
	}
	return all
}

func (t *trustStore) has(digest string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.load()[digest]
	return ok
}

func (t *trustStore) add(digest, name, path string, origins ...string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.path == "" {
		return fmt.Errorf("this machine has no user config directory to keep the answer in")
	}
	return t.change(func(all map[string]trusted) bool {
		all[digest] = trusted{Name: name, Path: path, At: time.Now().UTC().Format(time.RFC3339), FetchOrigins: origins}
		return true
	})
}

// change is the one way the store is written. It holds the store's lock across
// processes, reads what is on disk now, lets fn edit it, and replaces the file
// whole. A forget in a terminal and an add in the long-lived runner each see
// the other's result instead of overwriting it. A store that cannot be read is
// an error, never an empty store, so one bad read cannot erase every trust.
// The caller holds t.mu.
func (t *trustStore) change(fn func(all map[string]trusted) bool) error {
	unlock, err := lockBeside(t.path)
	if err != nil {
		return err
	}
	defer unlock()
	all := map[string]trusted{}
	b, err := os.ReadFile(t.path)
	switch {
	case err == nil && len(bytes.TrimSpace(b)) > 0:
		if err := json.Unmarshal(b, &all); err != nil {
			return fmt.Errorf("%s cannot be read (%v); it was left unchanged", t.path, err)
		}
	case err != nil && !os.IsNotExist(err):
		return err
	}
	if !fn(all) {
		return nil
	}
	out, _ := json.MarshalIndent(all, "", "  ")
	return replaceConfigFile(t.path, append(out, '\n'), 0o600)
}

// Truster asks the person whether a package may run. ok is false for a no,
// and for no answer.
type Truster func(name, publisher, version, path, digest, declared string) bool

// admitPackage decides whether a package named by a client may be run. A
// package whose digest is kept runs. Otherwise the person is asked; with
// nobody to ask (ask is nil), local-reach packages require prior owner trust.
func admitPackage(store *trustStore, ask Truster, dir string) (refusal string) {
	return admitPackageTree(store, ask, dir, nil)
}

// admitPackageTree is admitPackage for a package and the primitives it uses.
// The person is asked once, shown what every one of them declares, labelled
// with the name it is used under. A yes keeps the digest of each.
func admitPackageTree(store *trustStore, ask Truster, dir string, kids []*useNode) (refusal string) {
	digest, m, err := packageDigest(dir)
	if err != nil {
		return fmt.Sprintf("cannot read package for trust: %v", err)
	}
	return admitExactPackageTree(store, ask, dir, digest, m, kids)
}

func admitExactPackageTree(store *trustStore, ask Truster, dir, digest string, m *mf.Manifest, kids []*useNode) string {
	nodes := flattenUses(kids, "")
	all := store.load()
	var commands []string
	if _, trusted := all[digest]; needsPackageTrust(m) && !trusted {
		commands = append(commands, trustRecoveryCommand(store.path, dir, digest))
	}
	for _, n := range nodes {
		if _, trusted := all[n.Digest]; needsPackageTrust(n.Manifest) && !trusted {
			commands = append(commands, trustRecoveryCommand(store.path, n.Path, n.Digest))
		}
	}
	if len(commands) == 0 {
		return ""
	}
	declared := declares(m)
	for _, n := range nodes {
		declared += fmt.Sprintf("\nuses %s (%s@%s):\n  digest %s\n  %s", n.Name, n.Ref, n.Version, n.Digest, strings.ReplaceAll(declares(n.Manifest), "\n", "\n  "))
	}
	abs, _ := filepath.Abs(dir)
	if ask == nil || !ask(m.Metadata.Name, m.Metadata.Publisher, m.Metadata.Version, abs, digest, declared) {
		refusal := fmt.Sprintf("the person did not agree to run %s (digest %s)", m.Metadata.Name, digest)
		if store.path == "" {
			return refusal + "; the runner has no user configuration directory for terminal trust"
		}
		return fmt.Sprintf("%s. If your client cannot show the question, run the following in your own terminal on the machine running TAP. Review each package before confirming. The runner checks %q.\n%s", refusal, store.path, strings.Join(commands, "\n"))
	}
	if needsPackageTrust(m) {
		if err := store.add(digest, m.Metadata.Name, abs); err != nil {
			logf("trust      could not keep the answer for %s: %v", m.Metadata.Name, err)
		}
	}
	for _, n := range nodes {
		if err := store.add(n.Digest, m.Metadata.Name+"/"+n.Name, n.Path); err != nil {
			logf("trust      could not keep the answer for %s: %v", n.Name, err)
		}
	}
	return ""
}

func trustRecoveryCommand(storePath, dir, digest string) string {
	configDir, _ := filepath.Abs(filepath.Dir(filepath.Dir(storePath)))
	abs, _ := filepath.Abs(dir)
	quoteArg := func(arg string) string {
		if runtime.GOOS == "windows" {
			return "'" + strings.ReplaceAll(arg, "'", "''") + "'"
		}
		return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	return fmt.Sprintf("tap trust --config-dir %s --digest %s -- %s", quoteArg(configDir), digest, quoteArg(abs))
}

func newTrustStore() *trustStore { return &trustStore{path: defaultTrustPath()} }

// trustCommand records owner consent for one exact package.
func trustCommand(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tap trust", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var origins stringList
	fs.Var(&origins, "fetch-origin", "also permit requests to this exact declared origin for this package digest; repeat for each origin")
	expected := fs.String("digest", "", "require this exact package digest before asking for consent")
	list := fs.Bool("list", false, "list trusted packages and fetch grants")
	forget := fs.String("forget", "", "forget a trusted digest prefix, including its fetch grants")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	args = fs.Args()
	if *list || *forget != "" {
		if len(args) != 0 || len(origins) != 0 || *expected != "" || (*list && *forget != "") {
			fmt.Fprintln(stderr, "tap trust: --list and --forget cannot be combined with a package, digest or fetch grants")
			return 2
		}
		if *list {
			args = []string{"--list"}
		} else {
			args = []string{"--forget", *forget}
		}
	}
	store := newTrustStore()
	switch {
	case len(args) == 1 && args[0] == "--list":
		all := store.load()
		if len(all) == 0 {
			fmt.Fprintln(stdout, "no packages are trusted")
		}
		var digests []string
		for d := range all {
			digests = append(digests, d)
		}
		sort.Strings(digests)
		for _, d := range digests {
			fmt.Fprintf(stdout, "%s\t%s\t%s\n", d[:12], all[d].Name, all[d].Path)
			for _, origin := range all[d].FetchOrigins {
				fmt.Fprintln(stdout, "  fetch:", origin)
			}
			for _, kind := range all[d].FetchGrants {
				fmt.Fprintln(stdout, "  approved:", kind)
			}
		}
		return 0
	case len(args) == 2 && args[0] == "--forget":
		store.mu.Lock()
		removed := 0
		err := store.change(func(all map[string]trusted) bool {
			for d := range all {
				if strings.HasPrefix(d, args[1]) {
					delete(all, d)
					removed++
				}
			}
			return removed > 0
		})
		store.mu.Unlock()
		if err != nil {
			fmt.Fprintln(stderr, "tap trust:", err)
			return 1
		}
		fmt.Fprintf(stdout, "forgot %d package(s)\n", removed)
		return 0
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		if *expected != "" {
			decoded, err := hex.DecodeString(*expected)
			if err != nil || len(decoded) != 32 || *expected != strings.ToLower(*expected) {
				fmt.Fprintln(stderr, "tap trust: --digest needs the full lowercase SHA-256 digest from tap_load or tap_run")
				return 2
			}
		}
		digest, m, err := packageDigest(args[0])
		if err != nil {
			fmt.Fprintln(stderr, "tap trust:", err)
			return 1
		}
		if *expected != "" && *expected != digest {
			fmt.Fprintf(stderr, "tap trust: expected digest %s, but this TAP binary read %s. Check the package and runner version before retrying.\n", *expected, digest)
			return 1
		}
		abs, _ := filepath.Abs(args[0])
		for _, origin := range origins {
			if err := validateFetchGrant(m, origin); err != nil {
				fmt.Fprintln(stderr, "tap trust:", err)
				return 1
			}
		}
		summary := fmt.Sprintf("%s v%s by %s (digest %s)\nPackage: %s\nTrust store: %s\n%s", m.Metadata.Name, m.Metadata.Version, m.Metadata.Publisher, digest, abs, store.path, declares(m))
		for _, origin := range origins {
			summary += "\nand requests to " + origin + " (URLs, headers and bodies can send data there)"
		}
		ok, err := confirmTrust(summary)
		if err != nil {
			fmt.Fprintf(stderr, "tap trust: no terminal to ask on (%v). Trusting a package is the person's decision: run this in your own terminal, not from an agent.\n", err)
			return 1
		}
		if !ok {
			fmt.Fprintln(stderr, "tap trust: not trusted")
			return 1
		}
		fmt.Fprintln(stdout, summary)
		if err := store.add(digest, m.Metadata.Name, abs, origins...); err != nil {
			fmt.Fprintln(stderr, "tap trust:", err)
			return 1
		}
		fmt.Fprintln(stdout, "trusted: this package, as it is now, may run through a client that cannot ask. Edit it and it is asked about again.")
		for _, origin := range origins {
			fmt.Fprintf(stdout, "fetch approved for this digest: %s (declared methods only; URLs, headers and bodies can send data there)\n", origin)
		}
		return 0
	}
	fmt.Fprintln(stderr, "usage: tap trust [--config-dir DIR] [--digest DIGEST] [--fetch-origin ORIGIN] PACKAGE-DIR\n       tap trust --list\n       tap trust --forget DIGEST-PREFIX")
	return 2
}

func validateFetchGrant(m *mf.Manifest, origin string) error {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(u.Host, "* \t\r\n") {
		return fmt.Errorf("fetch grant must be an exact http(s) origin without credentials, a path or wildcard: %q", origin)
	}
	for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		if fetchAllowed(m.Fetch, method, u) {
			if p := declarationProblems(m); len(p) > 0 {
				return fmt.Errorf("invalid declaration: %s", strings.Join(p, "; "))
			}
			return nil
		}
	}
	return fmt.Errorf("fetch origin %q is not declared by this package", origin)
}

// addFetchGrant keeps a read fetch the person approved for digest.
func (t *trustStore) addFetchGrant(digest, kind string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.path == "" {
		return fmt.Errorf("this machine has no user config directory to keep the answer in")
	}
	return t.change(func(all map[string]trusted) bool {
		e := all[digest]
		for _, k := range e.FetchGrants {
			if k == kind {
				return false
			}
		}
		if e.At == "" {
			e.At = time.Now().UTC().Format(time.RFC3339)
		}
		e.FetchGrants = append(e.FetchGrants, kind)
		all[digest] = e
		return true
	})
}

func (t *trustStore) fetchGrants(digest string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.load()[digest].FetchGrants...)
}

func (t *trustStore) fetchOrigins(digest string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.load()[digest].FetchOrigins...)
}

// takeConfigDir removes a leading --config-dir DIR from args and points the
// runner's configuration at DIR, as `tap serve --config-dir` does, so `tap
// trust` and `tap bind` can write to the configuration a server reads.
func takeConfigDir(args []string) []string {
	if len(args) >= 2 && args[0] == "--config-dir" {
		dir := args[1]
		userConfigDir = func() (string, error) { return dir, nil }
		return args[2:]
	}
	return args
}
