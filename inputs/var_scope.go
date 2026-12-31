package inputs

import (
	"context"
	"maps"
	"strconv"
	"strings"

	"github.com/gruntwork-io/boilerplate/config"
	"github.com/gruntwork-io/boilerplate/variables"
)

// callerInputsKey names the map that holds the caller's values a second time,
// so a template can read a variable as {{ .X }} or as {{ .inputs.X }}.
const callerInputsKey = "inputs"

// varScope holds the variables of one template in the tree.
//
// A number or bool given for a string variable stays a number or bool in
// values, and only becomes a string in what data returns. The CLI does the
// same: it converts the value for the templates of the config that declares
// it, and hands each dependency the caller's value again. A dependency that
// takes the value by reference gets the string in the CLI. The number is kept
// even then, because the dependency can declare the name as a list, which has
// always accepted the number 5 here and fails to parse "5".
type varScope struct {
	values map[string]any

	// states holds the state of each name. A name with no entry is asGiven.
	states map[string]nameState
}

// nameState has two jobs. It says who sees the number or bool that values holds
// for a name, and who sees a string. It also says whether an entry with the type
// float in a dependency's variables block turns a whole number into a float64.
// It means nothing for a value of any other type.
type nameState int

const (
	// asGiven: everybody sees the value as it is, except that a float entry
	// still converts a whole number.
	asGiven nameState = iota

	// declaredInt: a boilerplate.yml declares the name an int, or an int entry
	// gives it a default. A float entry leaves the int alone: the CLI rejects
	// 5.0 for a declared int, so the caller meant an int, and the default is
	// one already. An entry with a reference passes this state on, but its own
	// type never sets it.
	declaredInt

	// declaredString: this template declares the name with the type string or
	// no type. Its files see a string. Its defaults and its dependencies see
	// the number or bool.
	declaredString

	// intAsString: this template declares the name as declaredString does, over
	// a name that was declaredInt. It acts as declaredString for this template
	// and as declaredInt for its dependencies.
	intAsString

	// stringByReference: a reference in a dependency's variables block filled
	// the name from a string variable. Files, defaults and dependencies all
	// see a string.
	stringByReference
)

// newVarScope returns an empty scope.
func newVarScope() varScope {
	return varScope{values: map[string]any{}, states: map[string]nameState{}}
}

// applyConfig returns the scope of a template whose boilerplate.yml is cfg,
// given the scope it inherits. applyConfigDefaults describes lenient.
func (s varScope) applyConfig(ctx context.Context, loc templateLocation, cfg *config.BoilerplateConfig, lenient bool) (varScope, error) {
	// Declare first, so a default can use a float that is declared after it.
	return s.declare(cfg.Variables...).applyDefaults(ctx, loc, cfg, lenient)
}

// applyDefaults returns the scope with applyConfigDefaults applied. The
// variables of cfg must be declared already.
//
// A default sees a string where a reference took the value from a string
// variable, and the caller's own number or bool where cfg declares a string.
// The CLI converts the caller's values only after it renders the defaults.
func (s varScope) applyDefaults(ctx context.Context, loc templateLocation, cfg *config.BoilerplateConfig, lenient bool) (varScope, error) {
	inherited := s.forDependency()

	values, err := applyConfigDefaults(ctx, loc, cfg, inherited.data(), lenient)
	if err != nil {
		return varScope{}, err
	}

	for name, state := range inherited.states {
		if value, ok := s.values[name]; ok && state == stringByReference {
			values[name] = value
		}
	}

	s.values = values

	return s, nil
}

// declare returns a copy of the scope with the declarations of its template
// applied.
func (s varScope) declare(declared ...variables.Variable) varScope {
	out := s.clone()

	// Set the states before declareFloats, which skips a name that is
	// declaredInt, intAsString or stringByReference. A float declared here
	// clears all three.
	for _, v := range declared {
		out.states[v.Name()] = out.states[v.Name()].declaredAs(v.Type())
	}

	return out.declareFloats(declared...)
}

// declaredAs returns the state of a name after a declaration with type t,
// given the state from before it.
func (n nameState) declaredAs(t variables.BoilerplateType) nameState {
	switch t {
	case variables.Int:
		return declaredInt
	case variables.String:
		if n == stringByReference {
			return n
		}

		if n == declaredInt || n == intAsString {
			return intAsString
		}

		return declaredString
	case variables.Enum:
		// This declaration changes nothing: the CLI doesn't turn a number
		// into an enum, and a string that a reference gave stays a string.
		return n
	default:
		return asGiven
	}
}

// declareFloats returns a copy of the scope in which every whole number for a
// float variable in declared is a float64.
//
// JavaScript writes 5.0 as 5 and that decodes to an int. The caller meant a
// float, so .inputs and the dependencies get the float64 too, and so does the
// value that the caller sends for one dependency as dep.name. A name that is
// declaredInt, intAsString or stringByReference keeps its int.
func (s varScope) declareFloats(declared ...variables.Variable) varScope {
	out := s.clone()
	callerInputs, _ := out.values[callerInputsKey].(map[string]any)

	for _, v := range declared {
		if v.Type() == variables.Float {
			out.wholeNumbersToFloats(out.values, v.Name())
			out.wholeNumbersToFloats(callerInputs, v.Name())
		}
	}

	return out
}

// data returns the variables as a template sees them. The caller's .inputs
// keeps its numbers and bools, as in the CLI, which never converts it.
func (s varScope) data() map[string]any {
	out := maps.Clone(s.values)

	for name, state := range s.states {
		if value, ok := out[name]; ok && (state == declaredString || state == intAsString || state == stringByReference) {
			out[name] = scalarToString(value)
		}
	}

	return out
}

// forDependency returns a copy of the scope for a dependency to inherit. It
// leaves out this template's string declarations, because the CLI hands a
// dependency the caller's values unconverted.
func (s varScope) forDependency() varScope {
	out := s.clone()

	for name, state := range out.states {
		if state == declaredString {
			delete(out.states, name)
		}

		if state == intAsString {
			out.states[name] = declaredInt
		}
	}

	return out
}

// clone returns a copy that can be changed without changing s. It copies the
// caller's inputs map too, which the caller reuses for its next render.
func (s varScope) clone() varScope {
	out := newVarScope()

	maps.Copy(out.values, s.values)
	maps.Copy(out.states, s.states)

	if callerInputs, ok := s.values[callerInputsKey].(map[string]any); ok {
		out.values[callerInputsKey] = maps.Clone(callerInputs)
	}

	return out
}

// set changes the value of name in place, for this template and the
// dependencies that inherit it.
func (s varScope) set(name string, value any, state nameState) {
	s.values[name] = value
	s.states[name] = state
}

// wholeNumbersToFloats changes the values of name and dep.name in place, for
// every dependency dep. The values are those of the scope or its .inputs.
func (s varScope) wholeNumbersToFloats(values map[string]any, name string) {
	for key, value := range values {
		if key == name || strings.HasSuffix(key, "."+name) {
			values[key] = s.states[key].wholeNumberToFloat(value)
		}
	}
}

// wholeNumberToFloat returns the value of a name in state n as a declaration
// with the type float leaves it. It returns any value but a whole number
// unchanged.
func (n nameState) wholeNumberToFloat(value any) any {
	if n == declaredInt || n == intAsString || n == stringByReference {
		return value
	}

	switch number := value.(type) {
	case int:
		return float64(number)
	case uint64:
		return float64(number)
	default:
		return value
	}
}

// scalarToString formats a number or bool as the CLI does for a string
// variable. It returns any other value unchanged, including the lists and maps
// that the CLI rejects, because they have always rendered here.
func scalarToString(value any) any {
	// ConvertType rejects a uint64.
	if number, ok := value.(uint64); ok {
		return strconv.FormatUint(number, 10)
	}

	text, err := variables.ConvertType(value, variables.NewStringVariable(""))
	if err != nil {
		return value
	}

	return text
}
