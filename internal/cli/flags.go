package cli

import (
	"fmt"
	"strings"
)

// flagSpec describes one CLI flag for the shared flag parser.
type flagSpec struct {
	names      []string
	takesValue bool
	set        func(value string) error
}

// helpFlagPresent reports whether args contain -h/--help anywhere.
func helpFlagPresent(args []string) bool {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			return true
		}
	}
	return false
}

// parseCommandFlags scans args allowing flags in any position (before or after
// positional arguments) and returns the positional arguments in order.
func parseCommandFlags(command string, args []string, specs []flagSpec) ([]string, error) {
	positionals := make([]string, 0, 1)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		spec := findFlagSpec(specs, arg)
		if spec == nil {
			if strings.HasPrefix(arg, "-") {
				return nil, fmt.Errorf("failed to parse %s flags: unknown flag: %s", command, arg)
			}
			positionals = append(positionals, arg)
			continue
		}
		if !spec.takesValue {
			if err := spec.set(""); err != nil {
				return nil, err
			}
			continue
		}
		if i+1 >= len(args) {
			return nil, fmt.Errorf("failed to parse %s flags: flag needs an argument: %s", command, arg)
		}
		i++
		if err := spec.set(args[i]); err != nil {
			return nil, err
		}
	}
	return positionals, nil
}

func findFlagSpec(specs []flagSpec, arg string) *flagSpec {
	for i := range specs {
		for _, name := range specs[i].names {
			if name == arg {
				return &specs[i]
			}
		}
	}
	return nil
}
