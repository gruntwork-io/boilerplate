//go:build !(js && wasm)

// Package parity_test checks that the full WASM build and the CLI render the
// same text and file names from the same template and values.
package parity_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gruntwork-io/boilerplate/cli"
	"github.com/gruntwork-io/boilerplate/cmd/wasm/internal/bundlewasm"
	"github.com/gruntwork-io/boilerplate/inputs"
)

const (
	buildTimeout = 5 * time.Minute
	runTimeout   = 2 * time.Minute

	// killDelay is how long a killed command's children may hold its output open.
	killDelay = 10 * time.Second
)

// The ways a row's boilerplate.yml declares the variable V.
const (
	undeclared = "undeclared"
	noType     = "no type"
	typeInt    = "int"
	typeFloat  = "float"
	typeString = "string"
	typeList   = "list"
	typeMap    = "map"
)

// The WASM functions a row runs through. renderFilesWithHandle also covers
// boilerplatePrepareBundle, which makes the handle.
const (
	renderTemplate        = "boilerplateRenderTemplate"
	renderFile            = "boilerplateRenderFile"
	renderFiles           = "boilerplateRenderFiles"
	renderFilesWithHandle = "boilerplateRenderFilesWithHandle"
	inputsMap             = "boilerplateInputsMap"
)

// row is one template rendered with one value of the variable V.
type row struct {
	template string

	// value is the text of V.
	value string

	// json is the variables JSON that the WASM gets.
	json string

	// yaml is the var file that the CLI gets.
	yaml string

	declaration string

	// want is the text both sides must give. It is empty in most rows, which
	// only compare the two sides.
	want string

	dependency dependency

	functions []string

	// inDependency puts the template in a dependency named child, which
	// inherits V. The declaration is the root's.
	inDependency bool

	// inFileName makes the template the name of a file. Each side then gives
	// the path it has for that file, not the file's text.
	inFileName bool

	// fails marks a template that must fail on both sides.
	fails bool
}

func (r *row) name() string {
	where := ""
	if r.inDependency {
		where = fmt.Sprintf(" in the root, template in a dependency %+v", r.dependency)
	}

	if r.inFileName {
		where = ", template in a file name"
	}

	return fmt.Sprintf("%s, V=%s, %s%s", r.template, r.value, r.declaration, where)
}

// dependency is what a row adds to its dependency.
type dependency struct {
	// entries are the variables that the root lists for the dependency, as
	// the items of a YAML flow list.
	entries string

	// declares are the variables in the dependency's own boilerplate.yml, as
	// the items of a YAML flow list.
	declares string

	// value is the text of child.V, which the caller sends for the dependency.
	value string
}

// group is a set of rows: each template with each value and declaration.
type group struct {
	want         string
	dependency   dependency
	templates    []string
	values       []string
	declarations []string
	inDependency bool
	fails        bool
}

func (g *group) rows() []row {
	rows := make([]row, 0, len(g.templates)*len(g.values)*len(g.declarations))

	for _, template := range g.templates {
		for _, value := range g.values {
			for _, declaration := range g.declarations {
				functions := []string{renderFile, renderFiles, renderFilesWithHandle}
				if declaration == undeclared && !g.inDependency {
					// renderTemplate reads no boilerplate.yml.
					functions = append(functions, renderTemplate)
				}

				json := callerVariables(value, g.dependency.value)
				yaml := json

				// The CLI rejects 5.0 for an int, whatever the dependency's entry calls it.
				floatEntry := declaration != typeInt && strings.Contains(g.dependency.entries, "type: float")
				if declaration == typeFloat || floatEntry {
					yaml = callerVariables(floatText(value), floatText(g.dependency.value))
				}

				rows = append(rows, row{
					template:     template,
					value:        value,
					json:         json,
					yaml:         yaml,
					declaration:  declaration,
					functions:    functions,
					want:         g.want,
					dependency:   g.dependency,
					inDependency: g.inDependency,
					fails:        g.fails,
				})
			}
		}
	}

	return rows
}

// callerVariables returns the caller's variables as a JSON object, which is
// also YAML. The object holds them a second time under inputs.
func callerVariables(value, dependencyValue string) string {
	values := `"V": ` + value
	if dependencyValue != "" {
		values += `, "child.V": ` + dependencyValue
	}

	return fmt.Sprintf(`{%s, "inputs": {%s}}`, values, values)
}

// floatText returns the text that makes value a float in the CLI. JavaScript
// writes the float 5.0 as 5, which the CLI rejects for a float.
func floatText(value string) string {
	if value == "" || strings.ContainsAny(value, `.e"`) {
		return value
	}

	return value + ".0"
}

const (
	printed  = `{{ .V }}`
	padded   = `{{ printf "%03d" .V }}`
	decimals = `{{ printf "%.2f" .V }}`
	counted  = `{{ range until .V }}x{{ end }}`
)

func compared(function, element, literal string) string {
	return fmt.Sprintf(`{{ if %s %s %s }}yes{{ else }}no{{ end }}`, function, element, literal)
}

// inContainer puts each value in the list or map that format holds.
func inContainer(format string, values []string) []string {
	containers := make([]string, 0, len(values))
	for _, value := range values {
		containers = append(containers, fmt.Sprintf(format, value))
	}

	return containers
}

// parityRows leaves out the values that only the CLI rejects for a declared
// type, such as 5.5 for an int, and until on a large int, which allocates a
// list of that length.
func parityRows() []row {
	smallInts := []string{"-5", "0", "5"}
	// A float64 holds 2^53 but not 2^53+1, so only the last int shows a decoder that goes through float64.
	ints := slices.Concat(smallInts, []string{"1000000", "123456789012", "9007199254740992", "9007199254740993"})
	floats := []string{"5.5", "5.0", "1e6", "1000000.0"}
	bools := []string{"true", "false"}
	texts := []string{`"hello"`, `"5"`, `"1000000"`}

	againstInt := []string{compared("eq", ".V", "5"), compared("gt", ".V", "5")}
	againstFloat := []string{compared("eq", ".V", "5.0"), compared("gt", ".V", "5.0")}
	againstText := []string{compared("eq", ".V", `"5"`), compared("gt", ".V", `"5"`)}

	formats := []string{printed, padded, decimals}
	numbersAndBools := slices.Concat(ints, floats, bools)

	groups := []group{
		// Numbers that stay numbers.
		{templates: slices.Concat(formats, againstInt), values: ints, declarations: []string{undeclared, typeInt}},
		{templates: []string{counted}, values: smallInts, declarations: []string{undeclared, typeInt}},
		{templates: slices.Concat(formats, againstFloat), values: ints, declarations: []string{typeFloat}},
		{templates: slices.Concat(formats, againstFloat), values: floats, declarations: []string{undeclared, typeFloat}},

		// Bools and strings, and strings that hold a number for a number variable.
		{templates: slices.Concat(formats, []string{compared("eq", ".V", "true")}), values: bools, declarations: []string{undeclared}},
		{templates: slices.Concat(formats, againstText), values: texts, declarations: []string{undeclared, noType, typeString}},
		{templates: slices.Concat(formats, againstInt), values: []string{`"5"`, `"1000000"`}, declarations: []string{typeInt}},
		{templates: slices.Concat(formats, againstFloat), values: []string{`"5"`, `"5.5"`}, declarations: []string{typeFloat}},

		// Numbers and bools that a declaration turns into strings.
		{templates: slices.Concat(formats, againstText), values: numbersAndBools, declarations: []string{noType, typeString}},

		// Lists and maps that are declared as such.
		{templates: []string{`{{ printf "%03d" (index .V 0) }}`}, values: []string{`[5]`}, declarations: []string{typeList}, want: "005"},
		{templates: []string{`{{ printf "%03d" .V.k }}`}, values: []string{`{"k": 5}`}, declarations: []string{typeMap}, want: "005"},

		// The caller's own value in .inputs, which a string declaration leaves a number.
		{templates: []string{`{{ printf "%03d" .inputs.V }}`}, values: []string{"5", "1000000"}, declarations: []string{noType, typeString}},
		{templates: []string{`{{ printf "%.2f" .inputs.V }}`}, values: []string{"5"}, declarations: []string{typeFloat}, want: "5.00"},

		// Templates that compare or count the wrong type.
		{templates: slices.Concat(againstInt, []string{counted}), values: []string{"5.5", "5.0", "1e6"}, declarations: []string{undeclared, typeFloat}, fails: true},
		{templates: slices.Concat(againstInt, []string{counted}), values: []string{"5"}, declarations: []string{typeFloat, noType, typeString}, fails: true},
		{templates: againstFloat, values: []string{"5"}, declarations: []string{undeclared, typeInt}, fails: true},
		{templates: slices.Concat(againstInt, []string{counted}), values: []string{"true", "false", `"5"`}, declarations: []string{undeclared}, fails: true},

		// The exact text, in case both sides break in the same way.
		{templates: []string{`count: {{ .V }}`}, values: []string{"1000000"}, declarations: []string{undeclared, typeInt, noType, typeString}, want: "count: 1000000"},
		{templates: []string{`id-{{ printf "%03d" .V }}`}, values: []string{"5"}, declarations: []string{undeclared, typeInt}, want: "id-005"},
		{templates: []string{`ratio: {{ printf "%.2f" .V }}`}, values: []string{"5"}, declarations: []string{typeFloat}, want: "ratio: 5.00"},
		{templates: []string{`ratio: {{ printf "%.2f" .V }}`}, values: []string{"5.0"}, declarations: []string{undeclared}, want: "ratio: 5.00"},

		// A dependency gets the caller's number for a string variable, and a
		// float64 for a float variable.
		{templates: []string{decimals}, values: []string{"5"}, declarations: []string{typeFloat}, inDependency: true, want: "5.00"},
		{templates: []string{decimals}, values: []string{"1000000"}, declarations: []string{typeFloat}, inDependency: true, want: "1000000.00"},
		{templates: []string{padded}, values: []string{"5"}, declarations: []string{typeString, noType, typeInt, undeclared}, inDependency: true, want: "005"},
		{templates: []string{printed}, values: []string{"1000000"}, declarations: []string{typeString, noType, typeInt, undeclared}, inDependency: true, want: "1000000"},
	}

	groups = slices.Concat(groups, containerGroups(ints, smallInts), dependencyGroups())

	var rows []row
	for i := range groups {
		rows = append(rows, groups[i].rows()...)
	}

	const million = `{"V": 1000000}`

	// V is declared, because boilerplateInputsMap lists only the files that a declared variable affects.
	return append(rows, row{
		template:    `{{ .V }}.txt`,
		value:       "1000000",
		json:        million,
		yaml:        million,
		declaration: typeInt,
		want:        "1000000.txt",
		functions:   []string{inputsMap},
		inFileName:  true,
	})
}

// containerGroups holds the rows for numbers in a list, a map and a map in a
// list.
func containerGroups(ints, smallInts []string) []group {
	containers := []struct{ format, element string }{
		{format: `[%s]`, element: `(index .V 0)`},
		{format: `{"k": %s}`, element: `.V.k`},
		{format: `[{"k": %s}]`, element: `(index .V 0).k`},
	}

	const groupsPerContainer = 3

	groups := make([]group, 0, groupsPerContainer*len(containers))

	for _, container := range containers {
		element := container.element

		groups = append(groups,
			group{
				templates: []string{
					printed,
					fmt.Sprintf(`{{ %s }}`, element),
					fmt.Sprintf(`{{ printf "%%03d" %s }}`, element),
					compared("eq", element, "5"),
					compared("gt", element, "5"),
				},
				values:       inContainer(container.format, ints),
				declarations: []string{undeclared},
			},
			group{
				templates:    []string{fmt.Sprintf(`{{ range until %s }}x{{ end }}`, element)},
				values:       inContainer(container.format, smallInts),
				declarations: []string{undeclared},
			},
			group{
				templates: []string{
					printed,
					fmt.Sprintf(`{{ %s }}`, element),
					fmt.Sprintf(`{{ printf "%%.2f" %s }}`, element),
					compared("eq", element, "5.0"),
					compared("gt", element, "5.0"),
				},
				values:       inContainer(container.format, []string{"5.0", "1e6"}),
				declarations: []string{undeclared},
			},
		)
	}

	return groups
}

// dependencyGroups holds the rows for a dependency that gets a value from the
// caller's child.V or from the variables that the root lists for it.
func dependencyGroups() []group {
	const (
		floatDefault       = `{name: V, type: float, default: 2.5}`
		floatFromV         = `{name: W, type: float, reference: V}`
		floatFromItself    = `{name: V, type: float, reference: V}`
		untypedFromV       = `{name: W, reference: V}`
		labelWithDecimals  = `{name: Label, default: '{{ printf "%.2f" .W }}'}`
		labelWithItself    = `{name: Label, default: '{{ printf "%.2f" .V }}'}`
		labelComparingText = `{name: Label, default: '{{ if eq .W "5" }}yes{{ else }}no{{ end }}'}`
		labelWithPaddedV   = `{name: Label, default: '{{ printf "%03d" .V }}'}`
		enumW              = `{name: W, type: enum, options: ["5", "10"]}`

		label            = `{{ .Label }}`
		decimalsOfW      = `{{ printf "%.2f" .W }}`
		paddedW          = `{{ printf "%03d" .W }}`
		decimalsInInputs = `{{ printf "%.2f" (index .inputs "child.V") }}`
	)

	five := []string{"5"}

	return []group{
		// A float that the caller sends as child.V, declared by the root or by its entry for the dependency.
		{templates: []string{decimals, decimalsInInputs}, values: five, declarations: []string{typeFloat}, inDependency: true, dependency: dependency{value: "7"}, want: "7.00"},
		{templates: []string{decimals}, values: five, declarations: []string{undeclared}, inDependency: true, dependency: dependency{value: "7", entries: floatDefault}, want: "7.00"},
		{templates: []string{decimals}, values: five, declarations: []string{undeclared}, inDependency: true, dependency: dependency{value: "7", entries: floatFromItself}, want: "7.00"},

		// A float entry with a reference, and an entry that reads it.
		{templates: []string{decimalsOfW}, values: five, declarations: []string{undeclared}, inDependency: true, dependency: dependency{entries: floatFromV}, want: "5.00"},
		{templates: []string{decimals}, values: five, declarations: []string{undeclared}, inDependency: true, dependency: dependency{entries: floatFromItself}, want: "5.00"},
		{templates: []string{label}, values: five, declarations: []string{undeclared}, inDependency: true, dependency: dependency{entries: floatFromV + ", " + labelWithDecimals}, want: "5.00"},
		{templates: []string{label}, values: five, declarations: []string{undeclared}, inDependency: true, dependency: dependency{entries: floatFromItself + ", " + labelWithItself}, want: "5.00"},

		// A float entry that refers to an int of the root gets the int.
		{templates: []string{paddedW}, values: five, declarations: []string{typeInt}, inDependency: true, dependency: dependency{entries: floatFromV}, want: "005"},

		// A default in the dependency sees a string from a reference, and the caller's own number.
		{templates: []string{label}, values: five, declarations: []string{noType, typeString}, inDependency: true, dependency: dependency{entries: untypedFromV, declares: labelComparingText}, want: "yes"},
		{templates: []string{label}, values: five, declarations: []string{noType, typeString}, inDependency: true, dependency: dependency{declares: `{name: V}, ` + labelWithPaddedV}, want: "005"},

		// An enum in the dependency gets a string from a reference.
		{templates: []string{compared("eq", ".W", `"5"`)}, values: five, declarations: []string{noType, typeString}, inDependency: true, dependency: dependency{entries: untypedFromV, declares: enumW}, want: "yes"},
		{templates: []string{label}, values: five, declarations: []string{noType, typeString}, inDependency: true, dependency: dependency{entries: untypedFromV, declares: enumW + ", " + labelComparingText}, want: "yes"},
	}
}

func TestWASMRendersLikeCLI(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "windows" {
		t.Skip("the WASM output doesn't depend on the host, so the Linux and macOS runs cover it")
	}

	if _, err := exec.LookPath("node"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("CI has to run the WASM, so node must be on the PATH: %v", err)
		}

		t.Skipf("running the WASM needs node on the PATH: %v", err)
	}

	rows := parityRows()
	wasmResults := renderWithWASM(t, rows)

	// A subtest's own TempDir has the template in its path, and the CLI renders the path as a template too.
	cliFolder := t.TempDir()

	for i := range rows {
		r := &rows[i]

		// Not in the subtest, because urfave/cli has package variables that parallel runs would race on.
		cliResult := renderWithCLI(t, filepath.Join(cliFolder, strconv.Itoa(i)), r)

		t.Run(r.name(), func(t *testing.T) {
			t.Parallel()

			for _, function := range r.functions {
				t.Run(function, func(t *testing.T) {
					t.Parallel()

					assertParity(t, r, cliResult, wasmResults[i][function])
				})
			}
		})
	}
}

// result is what one side gave for a row: the rendered text, or the error.
type result struct {
	Output string `json:"output"`
	Error  string `json:"error"`
}

func assertParity(t *testing.T, r *row, cliResult, wasmResult result) {
	t.Helper()

	if r.fails {
		cliCause := failureInTemplate(cliResult)
		require.NotEmpty(t, cliCause, "the CLI must fail in the template, and gave %+v", cliResult)
		assert.Equal(t, cliCause, failureInTemplate(wasmResult), "the WASM must fail as the CLI does, and gave %+v", wasmResult)

		return
	}

	require.Empty(t, cliResult.Error, "the CLI failed, and the WASM gave %+v", wasmResult)
	require.Empty(t, wasmResult.Error, "the WASM failed, and the CLI gave %+v", cliResult)
	assert.Equal(t, cliResult.Output, wasmResult.Output, "expected is the CLI, actual is the WASM")

	if r.want != "" {
		assert.Equal(t, r.want, wasmResult.Output)
	}
}

// failureInTemplate returns the part of a template error that both sides
// share, or nothing if r isn't a template error. Each side puts its own text
// in front of it.
func failureInTemplate(r result) string {
	start := strings.Index(r.Error, "at <")
	if start < 0 {
		return ""
	}

	return strings.TrimSpace(r.Error[start:])
}

// bundle returns the row's template folders and the output path of its
// template, which is empty if the template is a file name. The CLI gets the
// same files on disk.
func (r *row) bundle() (bundlewasm.TemplateBundle, string) {
	const declaresNothing = "variables: []\n"

	rootConfig := declaresNothing

	switch r.declaration {
	case undeclared:
	case noType:
		rootConfig = "variables:\n  - name: V\n"
	default:
		rootConfig = "variables:\n  - name: V\n    type: " + r.declaration + "\n"
	}

	bundle := bundlewasm.TemplateBundle{
		RootPath:     "root",
		Files:        map[string]string{"root/boilerplate.yml": rootConfig},
		Dependencies: map[string][]inputs.ResolvedDep{".": {}},
	}

	if r.inFileName {
		bundle.Files["root/"+r.template] = "text"

		return bundle, ""
	}

	if !r.inDependency {
		bundle.Files["root/out.txt"] = r.template

		return bundle, "out.txt"
	}

	bundle.Files["root/boilerplate.yml"] += "dependencies:\n  - name: child\n    template-url: ../child\n    output-folder: child\n    variables: [" + r.dependency.entries + "]\n"
	bundle.Files["child/boilerplate.yml"] = "variables: [" + r.dependency.declares + "]\n"
	bundle.Files["child/out.txt"] = r.template
	bundle.Dependencies["."] = []inputs.ResolvedDep{{Name: "child", BundlePath: "child", OutputFolder: "child"}}

	return bundle, "child/out.txt"
}

// renderWithCLI runs the CLI on the row's files, which it puts in dir.
func renderWithCLI(t *testing.T, dir string, r *row) result {
	t.Helper()

	const (
		folderMode = 0o755
		fileMode   = 0o644
	)

	bundle, outputPath := r.bundle()

	for name, contents := range bundle.Files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), folderMode))
		require.NoError(t, os.WriteFile(path, []byte(contents), fileMode))
	}

	varFile := filepath.Join(dir, "vars.yml")
	require.NoError(t, os.WriteFile(varFile, []byte(r.yaml), fileMode))

	outputFolder := filepath.Join(dir, "output")

	err := cli.CreateBoilerplateCli().Run([]string{
		"boilerplate",
		"--template-url", filepath.Join(dir, bundle.RootPath),
		"--output-folder", outputFolder,
		"--var-file", varFile,
		"--non-interactive",
		"--no-shell",
		"--missing-key-action", "error",
	})
	if err != nil {
		return result{Error: err.Error()}
	}

	if r.inFileName {
		files, err := os.ReadDir(outputFolder)
		require.NoError(t, err)
		require.Len(t, files, 1)

		return result{Output: files[0].Name()}
	}

	output, err := os.ReadFile(filepath.Join(outputFolder, outputPath))
	require.NoError(t, err)

	return result{Output: string(output)}
}

// request is one call for testdata/harness.cjs to make.
type request struct {
	Function string `json:"function"`
	Template string `json:"template"`
	Bundle   string `json:"bundle"`
	Path     string `json:"path"`
	Vars     string `json:"vars"`
}

// renderWithWASM builds the full WASM and renders every row with it in one
// Node process. It returns each row's results by function name.
func renderWithWASM(t *testing.T, rows []row) []map[string]result {
	t.Helper()

	var requests []request

	for i := range rows {
		r := &rows[i]

		bundle, outputPath := r.bundle()
		bundleJSON, err := json.Marshal(bundle)
		require.NoError(t, err)

		for _, function := range r.functions {
			requests = append(requests, request{
				Function: function,
				Template: r.template,
				Bundle:   string(bundleJSON),
				Path:     outputPath,
				Vars:     r.json,
			})
		}
	}

	requestsJSON, err := json.Marshal(requests)
	require.NoError(t, err)

	const wasmPackage = "github.com/gruntwork-io/boilerplate/cmd/wasm/full"

	// A build that runs into the timeout is killed and leaves its work folder in GOTMPDIR.
	forWASM := []string{"GOOS=js", "GOARCH=wasm", "GOTMPDIR=" + t.TempDir()}

	// go test serves a cached pass unless a file that this process itself
	// opened has changed. The sources are read by a child go build, and the
	// harness by Node, so list their folders here to make them count.
	sourceDirs := runCommand(t, runTimeout, nil, forWASM,
		"go", "list", "-deps", "-f", "{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}", wasmPackage)
	for _, dir := range append(strings.Split(strings.TrimSpace(string(sourceDirs)), "\n"), "testdata") {
		_, err := os.ReadDir(dir)
		require.NoError(t, err)
	}

	wasm := filepath.Join(t.TempDir(), "boilerplate-full.wasm")
	runCommand(t, buildTimeout, nil, forWASM,
		"go", "build", "-ldflags", "-s -w", "-o", wasm, wasmPackage)

	goRoot := strings.TrimSpace(string(runCommand(t, runTimeout, nil, nil, "go", "env", "GOROOT")))
	resultsJSON := runCommand(t, runTimeout, requestsJSON, nil,
		"node", filepath.Join("testdata", "harness.cjs"), filepath.Join(goRoot, "lib", "wasm", "wasm_exec.js"), wasm)

	var results []result
	require.NoError(t, json.Unmarshal(resultsJSON, &results))

	if len(results) != len(requests) {
		t.Fatalf("the harness gave %d results for %d requests", len(results), len(requests))
	}

	byRow := make([]map[string]result, len(rows))

	for i := range rows {
		byRow[i] = make(map[string]result, len(rows[i].functions))

		for _, function := range rows[i].functions {
			byRow[i][function] = results[0]
			results = results[1:]
		}
	}

	return byRow
}

// runCommand returns what the command wrote to stdout. It fails the test with
// the command's stderr if the command fails or takes longer than timeout.
func runCommand(t *testing.T, timeout time.Duration, stdin []byte, env []string, name string, args ...string) []byte {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(cmd.Environ(), env...)
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = killDelay

	if err := cmd.Run(); err != nil {
		t.Fatalf("%s failed: %v (timeout %s)\n%s", cmd, err, timeout, stderr.String())
	}

	return stdout.Bytes()
}
