package cli

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/urfave/cli/v2"

	"github.com/gruntwork-io/boilerplate/getterhelper"
	"github.com/gruntwork-io/boilerplate/manifest"
	"github.com/gruntwork-io/boilerplate/options"
	"github.com/gruntwork-io/boilerplate/variables"
)

// ParseCLIContext parses the command line context provided by the user and returns the BoilerplateOptions struct.
// With --output-root it opens that folder, and creates it if it doesn't exist. The caller closes opts.OutputRoot.
func ParseCLIContext(cliContext *cli.Context) (*options.BoilerplateOptions, error) {
	if err := checkOutputRootRead(cliContext.Args().Slice()); err != nil {
		return nil, err
	}

	vars, err := variables.ParseVars(cliContext.StringSlice(options.OptVar), cliContext.StringSlice(options.OptVarFile))
	if err != nil {
		return nil, err
	}

	missingKeyAction := options.DefaultMissingKeyAction
	missingKeyActionValue := cliContext.String(options.OptMissingKeyAction)

	if missingKeyActionValue != "" {
		missingKeyAction, err = options.ParseMissingKeyAction(missingKeyActionValue)
		if err != nil {
			return nil, err
		}
	}

	missingConfigAction := options.DefaultMissingConfigAction
	missingConfigActionValue := cliContext.String(options.OptMissingConfigAction)

	if missingConfigActionValue != "" {
		missingConfigAction, err = options.ParseMissingConfigAction(missingConfigActionValue)
		if err != nil {
			return nil, err
		}
	}

	templateURL, templateFolder, err := getterhelper.DetermineTemplateConfig(cliContext.String(options.OptTemplateURL))
	if err != nil {
		return nil, err
	}

	opts := &options.BoilerplateOptions{
		Vars:                    vars,
		ShellCommandAnswers:     make(map[string]bool),
		TemplateURL:             templateURL,
		TemplateFolder:          templateFolder,
		OutputFolder:            cliContext.String(options.OptOutputFolder),
		OnMissingKey:            missingKeyAction,
		OnMissingConfig:         missingConfigAction,
		NonInteractive:          cliContext.Bool(options.OptNonInteractive),
		NoHooks:                 cliContext.Bool(options.OptNoHooks),
		NoShell:                 cliContext.Bool(options.OptNoShell),
		DisableDependencyPrompt: cliContext.Bool(options.OptDisableDependencyPrompt),
		ExecuteAllShellCommands: false,
		Manifest:                cliContext.Bool(options.OptManifest) || cliContext.String(options.OptManifestFile) != "",
		ManifestFile:            cliContext.String(options.OptManifestFile),
		Parallelism:             cliContext.Int(options.OptParallelism),
	}

	if err := validateOptions(opts); err != nil {
		return nil, err
	}

	// IsSet, so that an empty value is an error and doesn't turn the check off.
	if cliContext.IsSet(options.OptOutputRoot) {
		outputs := []string{opts.OutputFolder}
		if opts.Manifest {
			outputs = append(outputs, manifestPath(opts))
		}

		opts.OutputRoot, err = options.OpenOutputRoot(cliContext.String(options.OptOutputRoot), opts.TemplateURL, outputs...)
		if err != nil {
			return nil, err
		}
	}

	return opts, nil
}

// checkOutputRootRead returns an ErrOutputRootOptionNotRead if --output-root is in args, the arguments that are left
// after the flags. The first argument that isn't a flag ends the flags, and those after it are ignored. For this flag
// that would mean a run that isn't confined, without a word about it.
func checkOutputRootRead(args []string) error {
	for _, arg := range args {
		name, _, _ := strings.Cut(arg, "=")
		if name != "-"+options.OptOutputRoot && name != "--"+options.OptOutputRoot {
			continue
		}

		// If args starts with a flag, a -- ended the flags. That one isn't in args itself.
		stoppedBy := options.RedactURL(args[0])
		if len(stoppedBy) > 1 && strings.HasPrefix(stoppedBy, "-") {
			stoppedBy = "--"
		}

		return fmt.Errorf("%w: the argument %q stopped the flags from being read, so --%s has to come before it", options.ErrOutputRootOptionNotRead, stoppedBy, options.OptOutputRoot)
	}

	return nil
}

// manifestPath returns the path that the manifest is written to, if opts.Manifest is set.
func manifestPath(opts *options.BoilerplateOptions) string {
	if opts.ManifestFile != "" {
		return opts.ManifestFile
	}

	return filepath.Join(opts.OutputFolder, manifest.DefaultManifestFilename)
}

// validateOptions checks that the options have reasonable values and returns an error if they don't.
func validateOptions(opts *options.BoilerplateOptions) error {
	if opts.TemplateURL == "" {
		return options.ErrTemplateURLOptionCannotBeEmpty
	}

	if err := getterhelper.ValidateTemplateURL(opts.TemplateURL); err != nil {
		return err
	}

	if opts.OutputFolder == "" {
		return options.ErrOutputFolderOptionCannotBeEmpty
	}

	return nil
}
