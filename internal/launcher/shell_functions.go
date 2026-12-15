package launcher

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	agents "fennec/internal/agentcmd"
)

// ShellIntegration is ShellIntegrationFor with every supported agent.
// Development tools and tests use it.
func ShellIntegration(shell, shims, dispatcher string) (string, error) {
	return ShellIntegrationFor(shell, shims, dispatcher, Supported)
}

// ShellIntegrationFor is ShellInit followed by one function per enabled agent
// and a prompt hook. In an interactive shell a function is found before any
// PATH entry, so a version manager that rebuilds PATH before each prompt
// (mise, direnv, asdf), a later PATH assignment or the command hash cannot
// bypass it. The hook moves the shims back to the front after other hooks.
//
// An agent that is off gets no function, and a function an earlier sourcing
// defined for it is removed. Once the shims directory is gone (every agent
// off, or Fennec removed) the hook takes Fennec's functions, PATH entry and
// itself out of the running shell (FEN-1405).
//
// The code starts no process and prints nothing, works with set -u, and
// never replaces an alias or a function the user defined: aliases expand
// before functions, so an aliased agent stays the user's (fen doctor agents
// reports it). Functions use the `function name` form, whose name is not
// subject to alias expansion.
func ShellIntegrationFor(shell, shims, dispatcher string, enabled map[string]bool) (string, error) {
	base, err := ShellInit(shell, shims)
	if err != nil {
		return "", err
	}
	if dispatcher == "" {
		return base, nil
	}
	if !filepath.IsAbs(dispatcher) || strings.ContainsAny(dispatcher, "\x00\r\n") {
		return "", fmt.Errorf("invalid dispatcher path")
	}
	names := agentCommandNames(enabled)
	switch shell {
	case "zsh", "bash":
		return base + posixFunctions(shell, shims, dispatcher, names), nil
	case "fish":
		return base + fishFunctions(shims, dispatcher, names), nil
	}
	return base, nil
}

// agentCommandNames is the commands of the enabled agents. Cursor brings its
// `agent` alias: the dispatcher runs it unchanged when it is not Cursor's CLI.
func agentCommandNames(enabled map[string]bool) []string {
	names := []string{}
	for id, on := range enabled {
		if !on || !Supported[id] {
			continue
		}
		names = append(names, agents.BinaryName(id))
		if id == "cursor" {
			names = append(names, agents.CursorAlias)
		}
	}
	sort.Strings(names)
	return names
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func posixFunctions(shell, shims, dispatcher string, names []string) string {
	var b strings.Builder
	b.WriteString("# Fennec agent functions\n")
	b.WriteString("fennec_shims=" + shQuote(shims) + "\n")
	// Ours are recorded so a later sourcing may redefine them.
	b.WriteString("fennec_functions=${fennec_functions-}\n")
	// zsh does not split an unquoted parameter into words.
	words := "$fennec_functions"
	if shell == "zsh" {
		words = "${=fennec_functions}"
	}
	// Functions an earlier sourcing defined for agents that are off now.
	b.WriteString("fennec_keep=\"\"\n")
	b.WriteString("for fennec_name in " + words + "; do\n")
	b.WriteString("  case \" " + strings.Join(names, " ") + " \" in\n")
	b.WriteString("    *\" $fennec_name \"*) fennec_keep=\"$fennec_keep $fennec_name\" ;;\n")
	b.WriteString("    *) unset -f \"$fennec_name\" 2>/dev/null ;;\n")
	b.WriteString("  esac\n")
	b.WriteString("done\n")
	b.WriteString("fennec_functions=$fennec_keep\n")
	b.WriteString("unset fennec_keep fennec_name\n")
	for _, name := range names {
		var taken string
		if shell == "zsh" {
			taken = "(( ${+aliases[" + name + "]} )) || { (( ${+functions[" + name + "]} )) && case \" $fennec_functions \" in *\" " + name + " \"*) false ;; *) true ;; esac }"
		} else {
			taken = "alias " + name + " >/dev/null 2>&1 || { declare -F " + name + " >/dev/null 2>&1 && case \" $fennec_functions \" in *\" " + name + " \"*) false ;; *) true ;; esac; }"
		}
		b.WriteString("if ! { " + taken + "; }; then\n")
		b.WriteString("  function " + name + " { case \"${" + PassthroughEnv + "-}\" in ''|0|false|FALSE) ;; *) command " + name + " \"$@\"; return ;; esac; if [ -x " + shQuote(dispatcher) + " ]; then " + shQuote(dispatcher) + " dispatch-stable " + name + " \"$@\"; else command " + name + " \"$@\"; fi; }\n")
		b.WriteString("  case \" $fennec_functions \" in *\" " + name + " \"*) ;; *) fennec_functions=\"$fennec_functions " + name + "\" ;; esac\n")
		b.WriteString("fi\n")
	}
	// The hook keeps the shims first after hooks that rebuild PATH. Without
	// the shims directory the integration is off: the hook then gives the
	// running shell back, since no startup file will be read again.
	b.WriteString(`function fennec_path_front {
  if [ -d "$fennec_shims" ]; then
    case ":${PATH-}:" in
      ":$fennec_shims:"*) return 0 ;;
    esac
  fi
  local fennec_rest="${PATH-}" fennec_clean="" fennec_part=""
  while [ -n "$fennec_rest" ]; do
    case "$fennec_rest" in
      *:*) fennec_part=${fennec_rest%%:*}; fennec_rest=${fennec_rest#*:} ;;
      *) fennec_part=$fennec_rest; fennec_rest="" ;;
    esac
    [ "$fennec_part" = "$fennec_shims" ] || fennec_clean="${fennec_clean:+$fennec_clean:}$fennec_part"
  done
  if [ -d "$fennec_shims" ]; then
    export PATH="$fennec_shims${fennec_clean:+:$fennec_clean}"
    return 0
  fi
  export PATH="$fennec_clean"
  for fennec_part in ` + words + `; do
    unset -f "$fennec_part" 2>/dev/null
  done
`)
	if shell == "zsh" {
		b.WriteString(`  precmd_functions=(${precmd_functions:#fennec_precmd})
  unset -f fennec_precmd fennec_path_front 2>/dev/null
  unset fennec_functions fennec_shims
  hash -r 2>/dev/null || true
}
function fennec_precmd {
  fennec_path_front
  (( ${+functions[fennec_path_front]} )) || return 0
  [ "${precmd_functions[-1]-}" = "fennec_precmd" ] || precmd_functions=(${precmd_functions:#fennec_precmd} fennec_precmd)
}
precmd_functions=(${precmd_functions:#fennec_precmd} fennec_precmd)
`)
	} else {
		b.WriteString(`  PROMPT_COMMAND=${PROMPT_COMMAND-}
  PROMPT_COMMAND=${PROMPT_COMMAND//;fennec_path_front/}
  PROMPT_COMMAND=${PROMPT_COMMAND//fennec_path_front;/}
  PROMPT_COMMAND=${PROMPT_COMMAND//fennec_path_front/}
  unset -f fennec_path_front 2>/dev/null
  unset fennec_functions fennec_shims
  hash -r 2>/dev/null || true
}
case ";${PROMPT_COMMAND-};" in
  *";fennec_path_front;"*) ;;
  *) PROMPT_COMMAND="${PROMPT_COMMAND:+$PROMPT_COMMAND;}fennec_path_front" ;;
esac
`)
	}
	return b.String()
}

func fishQuote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
}

// fishForget removes a function Fennec defined in this fish session.
func fishForget(name, indent string) string {
	flag := "fennec_function_" + strings.ReplaceAll(name, "-", "_")
	return indent + "if set -q " + flag + "\n" + indent + "    functions -e " + name + "\n" + indent + "    set -e " + flag + "\n" + indent + "end\n"
}

func fishFunctions(shims, dispatcher string, names []string) string {
	var b strings.Builder
	b.WriteString("# Fennec agent functions\n")
	enabled := map[string]bool{}
	for _, name := range names {
		enabled[name] = true
	}
	known := agentCommandNames(Supported)
	// Functions an earlier sourcing defined for agents that are off now.
	for _, name := range known {
		if !enabled[name] {
			b.WriteString(fishForget(name, ""))
		}
	}
	for _, name := range names {
		b.WriteString("if not functions -q " + name + "; or set -q fennec_function_" + strings.ReplaceAll(name, "-", "_") + "\n")
		b.WriteString("    function " + name + "\n")
		b.WriteString("        if set -q " + PassthroughEnv + "; and not contains -- (string lower -- \"$" + PassthroughEnv + "\") '' 0 false\n")
		b.WriteString("            command " + name + " $argv\n            return\n        end\n")
		b.WriteString("        if test -x " + fishQuote(dispatcher) + "\n")
		b.WriteString("            " + fishQuote(dispatcher) + " dispatch-stable " + name + " $argv\n")
		b.WriteString("        else\n            command " + name + " $argv\n        end\n    end\n")
		b.WriteString("    set -g fennec_function_" + strings.ReplaceAll(name, "-", "_") + " 1\n")
		b.WriteString("end\n")
	}
	// Without the shims directory the integration is off: the hook then gives
	// the running shell back, since no startup file will be read again.
	b.WriteString("function fennec_path_front --on-event fish_prompt\n")
	b.WriteString("    set -l fennec_shims " + fishQuote(shims) + "\n")
	b.WriteString("    if test -d \"$fennec_shims\"; and test \"$PATH[1]\" = \"$fennec_shims\"\n        return\n    end\n")
	b.WriteString("    set -l fennec_clean\n")
	b.WriteString("    for fennec_part in $PATH\n        test \"$fennec_part\" != \"$fennec_shims\"; and set -a fennec_clean $fennec_part\n    end\n")
	b.WriteString("    if test -d \"$fennec_shims\"\n        set -gx PATH $fennec_shims $fennec_clean\n        return\n    end\n")
	b.WriteString("    set -gx PATH $fennec_clean\n")
	for _, name := range known {
		b.WriteString(fishForget(name, "    "))
	}
	b.WriteString("    functions -e fennec_path_front\n")
	b.WriteString("end\n")
	return b.String()
}
