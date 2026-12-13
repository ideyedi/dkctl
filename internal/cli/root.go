// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ideyedi

// Package cli defines the dkctl cobra command tree.
package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ideyedi/dkctl/internal/eksauth"
	"github.com/ideyedi/dkctl/internal/home"
	"github.com/ideyedi/dkctl/internal/logx"
)

// App carries state shared by all commands.
type App struct {
	Out    io.Writer
	ErrOut io.Writer
	In     io.Reader

	homeFlag string
	logLevel string
	paths    *home.Paths
	// homeErr is the --home resolution error that doctor reports itself.
	homeErr error
	// homeChecked is set once the unsafe-home warning check ran.
	homeChecked bool
}

// Paths resolves (once) and returns the dkctl home layout.
func (a *App) Paths() (home.Paths, error) {
	if a.paths != nil {
		return *a.paths, nil
	}
	if a.homeErr != nil {
		return home.Paths{}, a.homeErr
	}
	p, err := home.Resolve(a.homeFlag)
	if err != nil {
		return home.Paths{}, err
	}
	a.paths = &p
	return p, nil
}

// ExitError carries a specific process exit code.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit code %d", e.Code)
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// Exit wraps err with an exit code.
func Exit(code int, err error) error { return &ExitError{Code: code, Err: err} }

// ExitCode maps an error to a process exit code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	// Errors from other packages (e.g. standard.Error) may carry a code.
	var ec interface{ ExitCode() int }
	if errors.As(err, &ec) {
		return ec.ExitCode()
	}
	return 1
}

// homeResolveError marks a --home resolution error of applyGlobals, so
// doctor can report it as its check 1 instead of failing.
type homeResolveError struct{ err error }

func (e *homeResolveError) Error() string { return e.err.Error() }
func (e *homeResolveError) Unwrap() error { return e.err }

// applyGlobals applies the log level and --home to the process. levelGiven
// reports whether a --log-level was on the command line (level is its
// value); otherwise DKCTL_LOG_LEVEL (set by a parent dkctl) is used when
// present. An invalid DKCTL_LOG_LEVEL never fails the command: it would
// break every kubectl call through the exec plugin `dkctl eks token`
// (6.1.4). It is warned about on stderr, the default level is used and
// the variable is removed so children do not repeat the warning. A --home
// error is a *homeResolveError.
func (a *App) applyGlobals(level string, levelGiven bool) error {
	if !levelGiven {
		if v := os.Getenv(logx.EnvLevel); v != "" {
			if _, err := logx.ParseLevel(v); err != nil {
				a.warnBadEnvLevel(err)
				_ = os.Unsetenv(logx.EnvLevel)
			} else {
				level = v
			}
		}
	}
	if err := setLogLevel(level, levelGiven); err != nil {
		return err
	}
	if a.homeFlag != "" {
		p, err := home.Resolve(a.homeFlag)
		if err != nil {
			return &homeResolveError{err}
		}
		a.paths = &p
		// Propagate to children (kubectl exec plugins, k9s, shims).
		_ = os.Setenv(home.EnvHome, p.Root)
	}
	return nil
}

// defaultLogLevel is the --log-level default (spec 5.1).
const defaultLogLevel = "warn"

// warnBadEnvLevel writes the one-line stderr warning for an invalid
// DKCTL_LOG_LEVEL (err is the parse error).
func (a *App) warnBadEnvLevel(err error) {
	w := a.ErrOut
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, "경고: %s 값을 무시하고 기본 로그 레벨(%s)을 씁니다: %v\n", logx.EnvLevel, defaultLogLevel, err)
}

// strippedLevel returns the --log-level that a DisableFlagParsing command
// (kubectl, tui) receives in args: cobra parses no flag for them, and
// global flags given before the command name are passed on in args too.
// Its RunE strips and applies them (StripGlobalFlags); the root
// PersistentPreRunE uses this so that such a flag, not DKCTL_LOG_LEVEL,
// decides the level (and an invalid DKCTL_LOG_LEVEL is not warned about).
// A malformed flag list (e.g. "--log-level" without a value) is returned
// as is; the RunE would report the same error.
// cobra's __complete commands also disable flag parsing, but their args
// are the command line being completed, not flags: they are skipped.
func strippedLevel(cmd *cobra.Command, args []string) (string, bool, error) {
	if !cmd.DisableFlagParsing || cmd.Name() == cobra.ShellCompRequestCmd || cmd.Name() == cobra.ShellCompNoDescRequestCmd {
		return "", false, nil
	}
	g, _, err := StripGlobalFlags(args)
	if err != nil {
		return "", false, err
	}
	if g.LogLevel == "" {
		return "", false, nil
	}
	return g.LogLevel, true, nil
}

// setLogLevel sets the dkctl log level; with export it also sets
// DKCTL_LOG_LEVEL so children (the kubeconfig exec plugin run by the
// embedded kubectl or k9s) log at the same level.
func setLogLevel(level string, export bool) error {
	if err := logx.SetLevel(level); err != nil {
		return Exit(1, err)
	}
	if export {
		_ = os.Setenv(logx.EnvLevel, level)
	}
	return nil
}

// skipHomeCheck lists the commands that do not get the unsafe-home
// warning: eks token, login and auth whoami (eksauth warns itself), doctor
// (check 15), the embedded kubectl and the commands that write nothing.
var skipHomeCheck = map[string]bool{
	"eks token": true, "login": true, "auth whoami": true, "doctor": true,
	"version": true, "help": true, "completion": true, "kubectl": true,
	cobra.ShellCompRequestCmd: true, cobra.ShellCompNoDescRequestCmd: true,
}

// warnUnsafeHome writes, once per process, a stderr warning when the dkctl
// home or cache directory is not owned by the user or is group/other
// writable (spec 5.5.1). Failures to resolve the home never block cmd.
func (a *App) warnUnsafeHome(cmd *cobra.Command, args []string) {
	if a.homeChecked || runtime.GOOS == "windows" || cmd.HasSubCommands() {
		return
	}
	rel := strings.Fields(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()))
	if len(rel) == 0 || skipHomeCheck[rel[0]] || skipHomeCheck[strings.Join(rel, " ")] {
		return
	}
	a.homeChecked = true
	p, err := a.Paths()
	if cmd.DisableFlagParsing {
		// tui: --home is stripped from args later in RunE.
		if g, _, serr := StripGlobalFlags(args); serr == nil && g.Home != "" {
			p, err = home.Resolve(g.Home)
		}
	}
	if err != nil {
		return
	}
	var bad []string
	for _, d := range []string{p.Root, p.CacheDir()} {
		if _, err := os.Stat(d); err != nil {
			continue
		}
		if err := eksauth.DirSecure(d); err != nil {
			bad = append(bad, err.Error())
		}
	}
	if len(bad) > 0 {
		fmt.Fprintf(a.ErrOut, "경고: dkctl 홈이 안전하지 않습니다(%s). 다른 사용자가 이 디렉터리의 kubeconfig exec 명령과 k9s 플러그인을 바꿔치기할 수 있습니다. chmod 700으로 바꾸거나 본인 소유 경로를 --home으로 지정하세요\n", strings.Join(bad, "; "))
	}
}

// NewRootCommand builds the dkctl command tree.
func NewRootCommand(app *App) *cobra.Command {
	if app.Out == nil {
		app.Out = os.Stdout
	}
	if app.ErrOut == nil {
		app.ErrOut = os.Stderr
	}
	if app.In == nil {
		app.In = os.Stdin
	}
	root := &cobra.Command{
		Use:           "dkctl",
		Short:         "EKS 운영 도구 묶음: kubectl, k9s, AWS 프로필 권한 분리, 표준 설정 배포",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if f := cmd.Flags().Lookup("home"); f != nil && f.Changed && app.homeFlag == "" {
				return missingFlagValue("--home")
			}
			level, levelGiven := app.logLevel, false
			if f := cmd.Flags().Lookup("log-level"); f != nil && f.Changed {
				if strings.TrimSpace(app.logLevel) == "" {
					return missingFlagValue("--log-level")
				}
				levelGiven = true
			} else if l, ok, err := strippedLevel(cmd, args); err != nil {
				return err
			} else if ok {
				level, levelGiven = l, true
			}
			if err := app.applyGlobals(level, levelGiven); err != nil {
				// doctor reports an unusable home as its check 1 and runs
				// the other checks. The log level is already applied when
				// the home fails.
				var he *homeResolveError
				if !isDoctor(cmd) || !errors.As(err, &he) {
					return err
				}
				app.homeErr = he.err
			}
			app.warnUnsafeHome(cmd, args)
			return nil
		},
	}
	root.SetOut(app.Out)
	root.SetErr(app.ErrOut)
	root.SetIn(app.In)
	root.PersistentFlags().StringVar(&app.homeFlag, "home", "", "dkctl 홈 디렉터리 (기본값: $DKCTL_HOME, 그다음 <사용자 홈>/.dkctl)")
	root.PersistentFlags().StringVar(&app.logLevel, "log-level", defaultLogLevel, "로그 레벨: error|warn|info|debug")

	for _, add := range commandBuilders {
		root.AddCommand(add(app))
	}
	// Create the default help and completion commands now so the tree walks
	// below see them (cobra would otherwise add them inside Execute).
	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	root.SetUsageTemplate(usageTemplate(root.UsageTemplate()))
	localizeDefaults(root)
	guardGroups(root)
	guardHelpTopics(root)
	registerCompletions(app, root)
	return root
}

// isDoctor reports whether cmd is "dkctl doctor".
func isDoctor(cmd *cobra.Command) bool {
	return cmd.Name() == "doctor" && cmd.HasParent() && !cmd.Parent().HasParent()
}

// groupAnnotation marks the commands guardGroups made runnable only to
// reject unknown subcommands; their usage line stays "<path> [command]".
const groupAnnotation = "dkctl/group"

func init() {
	cobra.AddTemplateFunc("koFlagUsages", koFlagUsages)
	cobra.AddTemplateFunc("koUseLine", koUseLine)
}

// usageTemplate localizes cobra's usage template: Korean headings and
// placeholders ("[명령]", "[플래그]"), flag defaults as "(기본값: …)" and no
// "<group> [flags]" line for groups.
func usageTemplate(tmpl string) string {
	tmpl = usageHeadings.Replace(tmpl)
	return strings.NewReplacer(
		"{{if .Runnable}}", `{{if and .Runnable (not (index .Annotations "`+groupAnnotation+`"))}}`,
		"{{.UseLine}}", "{{koUseLine .}}",
		"{{.CommandPath}} [command]", "{{.CommandPath}} [명령]",
		"{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}", "{{koFlagUsages .LocalFlags | trimTrailingWhitespaces}}",
		"{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}", "{{koFlagUsages .InheritedFlags | trimTrailingWhitespaces}}",
	).Replace(tmpl)
}

// koUseLine is cobra's UseLine with "[플래그]" for "[flags]". The
// passthrough commands (kubectl, tui) parse no flags of their own: their
// arguments go to upstream as is, so they get no flags placeholder.
func koUseLine(c *cobra.Command) string {
	line, hadFlags := strings.CutSuffix(c.UseLine(), " [flags]")
	if hadFlags && !c.DisableFlagParsing {
		line += " [플래그]"
	}
	return line
}

// flagDefault matches pflag's "(default …)" suffix of a flag usage line.
var flagDefault = regexp.MustCompile(`(?m) \(default (.+)\)$`)

// koFlagUsages is pflag's FlagUsages with the defaults in Korean.
func koFlagUsages(fs *pflag.FlagSet) string {
	return flagDefault.ReplaceAllString(fs.FlagUsages(), " (기본값: $1)")
}

// usageHeadings translates the headings of cobra's usage template.
// "Examples:" stays as is (TestTUIHelpHasExample checks for it).
var usageHeadings = strings.NewReplacer(
	"Usage:", "사용법:",
	"Aliases:", "별칭:",
	"Available Commands:", "명령:",
	"Additional Commands:", "기타 명령:",
	"Global Flags:", "전역 플래그:",
	"Flags:", "플래그:",
	"Additional help topics:", "추가 도움말:",
	`Use "{{.CommandPath}} [command] --help" for more information about a command.`, `명령별 도움말: "{{.CommandPath}} [command] --help"`,
)

// localizeDefaults translates the help flag and the cobra-provided help
// and completion commands.
func localizeDefaults(c *cobra.Command) {
	topLevel := c.HasParent() && !c.Parent().HasParent()
	switch {
	case topLevel && c.Name() == "help":
		c.Short = "명령의 도움말을 출력합니다"
		c.Long = "'dkctl help <명령>'으로 명령의 자세한 도움말을 봅니다."
	case topLevel && c.Name() == "completion":
		c.Short = "셸 자동 완성 스크립트를 출력합니다"
		c.Long = "지정한 셸의 dkctl 자동 완성 스크립트를 출력합니다. 사용법은 각 하위 명령의 도움말을 보세요."
	case c.HasParent() && c.Parent().Name() == "completion" && c.Parent().HasParent() && !c.Parent().Parent().HasParent():
		c.Short = c.Name() + " 자동 완성 스크립트를 출력합니다"
		if long, ok := completionLong[c.Name()]; ok {
			c.Long = strings.ReplaceAll(long, "{{root}}", c.Root().Name())
		}
		if f := c.Flags().Lookup("no-descriptions"); f != nil {
			f.Usage = "완성 후보의 설명을 빼고 출력"
		}
	}
	c.InitDefaultHelpFlag()
	if f := c.Flags().Lookup("help"); f != nil {
		f.Usage = "도움말 출력"
	}
	for _, sub := range c.Commands() {
		localizeDefaults(sub)
	}
}

// completionLong is the Korean help of the per-shell completion commands
// ("{{root}}" is the root command name).
var completionLong = map[string]string{
	"bash": `bash 자동 완성 스크립트를 출력합니다.

이 스크립트는 'bash-completion' 패키지가 필요합니다. 설치되어 있지 않으면
OS 패키지 관리자로 설치하세요.

현재 셸에서 바로 쓰려면:

	source <({{root}} completion bash)

새 셸마다 쓰려면 한 번만 실행하세요.

Linux:

	{{root}} completion bash > /etc/bash_completion.d/{{root}}

macOS:

	{{root}} completion bash > $(brew --prefix)/etc/bash_completion.d/{{root}}

새 셸을 열어야 적용됩니다.
`,
	"zsh": `zsh 자동 완성 스크립트를 출력합니다.

셸 자동 완성이 켜져 있지 않다면 먼저 한 번 실행하세요:

	echo "autoload -U compinit; compinit" >> ~/.zshrc

현재 셸에서 바로 쓰려면:

	source <({{root}} completion zsh)

새 셸마다 쓰려면 한 번만 실행하세요.

Linux:

	{{root}} completion zsh > "${fpath[1]}/_{{root}}"

macOS:

	{{root}} completion zsh > $(brew --prefix)/share/zsh/site-functions/_{{root}}

새 셸을 열어야 적용됩니다.
`,
	"fish": `fish 자동 완성 스크립트를 출력합니다.

현재 셸에서 바로 쓰려면:

	{{root}} completion fish | source

새 셸마다 쓰려면 한 번만 실행하세요:

	{{root}} completion fish > ~/.config/fish/completions/{{root}}.fish

새 셸을 열어야 적용됩니다.
`,
	"powershell": `PowerShell 자동 완성 스크립트를 출력합니다.

현재 셸에서 바로 쓰려면:

	{{root}} completion powershell | Out-String | Invoke-Expression

새 셸마다 쓰려면 위 명령의 출력을 PowerShell 프로필에 추가하세요.
`,
}

// guardGroups makes every command that only groups subcommands (root, auth,
// config, ...) fail on an unknown subcommand instead of printing its help
// and exiting 0. Without arguments it still prints the help.
func guardGroups(c *cobra.Command) {
	for _, sub := range c.Commands() {
		guardGroups(sub)
	}
	// Args of a non-runnable command is never consulted, so replacing it
	// (e.g. cobra's NoArgs on "completion") loses nothing.
	if !c.HasSubCommands() || c.Runnable() {
		return
	}
	c.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return Exit(1, unknownCommandError(cmd.CommandPath(), args[0], cmd))
		}
		return nil
	}
	c.RunE = func(cmd *cobra.Command, _ []string) error { return cmd.Help() }
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[groupAnnotation] = "true"
}

// guardHelpTopics makes "dkctl help <topic>" fail (exit 1) when the topic
// names no command, e.g. "dkctl help foo" or "dkctl help cache clr".
// The group Args validators of guardGroups keep cobra's Find from
// reporting these, so the help command checks the leftover args itself.
func guardHelpTopics(root *cobra.Command) {
	h := findCommand(root, "help")
	if h == nil {
		return
	}
	h.Run = nil
	h.RunE = func(c *cobra.Command, args []string) error {
		cmd, rest, err := c.Root().Find(args)
		if err != nil || cmd == nil {
			return Exit(1, fmt.Errorf("도움말 주제를 찾을 수 없습니다: %s. 'dkctl help'로 명령 목록을 확인하세요", strings.Join(args, " ")))
		}
		// Leftover args name no subcommand: unknown for a group, and a
		// leaf command has no subcommands at all ("dkctl help version
		// extra" is a typo, not a help topic). The passthrough commands
		// (kubectl, tui) hand them to upstream, which has its own
		// subcommands: show the wrapper help and point to upstream help.
		if len(rest) > 0 && !cmd.DisableFlagParsing {
			if cmd.HasSubCommands() {
				return Exit(1, unknownCommandError(cmd.CommandPath(), rest[0], cmd))
			}
			return Exit(1, fmt.Errorf("%s 명령에는 하위 명령이 없습니다: %q. '%s --help'로 사용법을 확인하세요", cmd.CommandPath(), rest[0], cmd.CommandPath()))
		}
		cmd.InitDefaultHelpFlag()
		if err := cmd.Help(); err != nil {
			return err
		}
		if len(rest) > 0 {
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "\n하위 명령의 도움말: '%s %s --help'\n", cmd.CommandPath(), strings.Join(rest, " "))
			return err
		}
		return nil
	}
}

// unknownCommandError is the Korean "unknown command" error; cmd, when not
// nil, supplies suggestions.
func unknownCommandError(path, name string, cmd *cobra.Command) error {
	msg := fmt.Sprintf("%s에 %q 명령이 없습니다", path, name)
	if cmd != nil && !cmd.DisableSuggestions {
		if cmd.SuggestionsMinimumDistance <= 0 {
			cmd.SuggestionsMinimumDistance = 2
		}
		if s := cmd.SuggestionsFor(name); len(s) > 0 {
			msg += fmt.Sprintf("(비슷한 명령: %s)", strings.Join(s, ", "))
		}
	}
	return fmt.Errorf("%s. '%s --help'로 명령 목록을 확인하세요", msg, path)
}

// commandBuilders is filled by each command file's init().
var commandBuilders []func(*App) *cobra.Command

func register(f func(*App) *cobra.Command) { commandBuilders = append(commandBuilders, f) }

// Execute runs the dkctl root command with args (without argv[0]) and
// returns the process exit code.
func Execute(args []string) int {
	return execute(&App{}, args)
}

func execute(app *App, args []string) int {
	root := NewRootCommand(app)
	if args == nil {
		args = []string{}
	}
	root.SetArgs(args)
	cmd, err := root.ExecuteC()
	if err != nil {
		var ee *ExitError
		if !errors.As(err, &ee) || ee.Err != nil {
			fmt.Fprintf(app.ErrOut, "오류: %s\n", userMessage(cmd, err))
		}
	}
	return ExitCode(err)
}

// permissionHint is appended to permission errors on local files.
const permissionHint = "권한을 확인하거나 --home/DKCTL_HOME으로 다른 경로를 지정하세요"

// cobraErrors translates cobra/pflag's English usage errors.
var cobraErrors = []struct {
	re *regexp.Regexp
	fn func(m []string) string
}{
	{regexp.MustCompile(`^unknown command "(.*)" for "(.*?)"`), func(m []string) string {
		return unknownCommandError(m[2], m[1], nil).Error()
	}},
	{regexp.MustCompile(`^accepts (\d+) arg\(s\), received (\d+)$`), func(m []string) string {
		return fmt.Sprintf("인자 개수가 맞지 않습니다: %s개가 필요한데 %s개를 받았습니다", m[1], m[2])
	}},
	{regexp.MustCompile(`^requires at least (\d+) arg\(s\), only received (\d+)$`), func(m []string) string {
		return fmt.Sprintf("인자가 부족합니다: 최소 %s개가 필요한데 %s개를 받았습니다", m[1], m[2])
	}},
	{regexp.MustCompile(`^accepts at most (\d+) arg\(s\), received (\d+)$`), func(m []string) string {
		return fmt.Sprintf("인자가 너무 많습니다: 최대 %s개까지 받는데 %s개를 받았습니다", m[1], m[2])
	}},
	{regexp.MustCompile(`^accepts between (\d+) and (\d+) arg\(s\), received (\d+)$`), func(m []string) string {
		return fmt.Sprintf("인자 개수가 맞지 않습니다: %s~%s개가 필요한데 %s개를 받았습니다", m[1], m[2], m[3])
	}},
	{regexp.MustCompile(`^unknown flag: (\S+)$`), func(m []string) string {
		return "알 수 없는 플래그: " + m[1]
	}},
	{regexp.MustCompile(`^unknown shorthand flag: '(.)' in -\S+$`), func(m []string) string {
		return "알 수 없는 플래그: -" + m[1]
	}},
	{regexp.MustCompile(`^flag needs an argument: '(.)' in -\S+$`), func(m []string) string {
		return fmt.Sprintf("-%s %s", m[1], ErrMissingFlagValue)
	}},
	{regexp.MustCompile(`^flag needs an argument: (\S+)$`), func(m []string) string {
		return fmt.Sprintf("%s %s", m[1], ErrMissingFlagValue)
	}},
	// Fallback for a bad-value message that is not a *pflag.InvalidValueError.
	{regexp.MustCompile(`^invalid argument "(.*)" for "(?:-\S, )?(--?\S+)" flag: `), func(m []string) string {
		return fmt.Sprintf("%s 플래그 값이 올바르지 않습니다: %q", m[2], m[1])
	}},
	{regexp.MustCompile(`^bad flag syntax: (.*)$`), func(m []string) string {
		return "플래그 형식이 올바르지 않습니다: " + m[1]
	}},
	{regexp.MustCompile(`^required flag\(s\) (.*) not set$`), func(m []string) string {
		names := strings.Split(m[1], ", ")
		for i, n := range names {
			names[i] = "--" + strings.Trim(n, `"`)
		}
		return "필수 플래그를 지정하지 않았습니다: " + strings.Join(names, ", ")
	}},
}

// invalidFlagValue is the Korean text of a pflag bad-value error, with
// what the flag expects for the common value types.
func invalidFlagValue(e *pflag.InvalidValueError) string {
	f := e.GetFlag()
	msg := fmt.Sprintf("--%s 플래그 값이 올바르지 않습니다: %q", f.Name, e.GetValue())
	typ := f.Value.Type()
	switch {
	case typ == "bool":
		return msg + " (true 또는 false를 지정하세요)"
	case typ == "duration":
		return msg + " (30s, 5m 같은 기간을 지정하세요)"
	case strings.HasPrefix(typ, "int") || strings.HasPrefix(typ, "uint"):
		return msg + " (정수를 지정하세요)"
	case strings.HasPrefix(typ, "float"):
		return msg + " (숫자를 지정하세요)"
	}
	if cause := errors.Unwrap(e); cause != nil {
		return fmt.Sprintf("%s (%v)", msg, cause)
	}
	return msg
}

// userMessage is the stderr text for err: cobra's English usage errors are
// translated (with a pointer to the command help) and permission errors
// on local files get the path and a hint.
func userMessage(cmd *cobra.Command, err error) string {
	msg := err.Error()
	helpHint := func(out string) string {
		if cmd != nil {
			out += fmt.Sprintf(". '%s --help'로 사용법을 확인하세요", cmd.CommandPath())
		}
		return out
	}
	// A global flag without a value (--home=, --log-level=). The kubectl
	// and tui help is upstream's and does not list dkctl's global flags;
	// the dkctl help does.
	if errors.Is(err, ErrMissingFlagValue) {
		if cmd != nil && cmd.DisableFlagParsing {
			cmd = cmd.Root()
		}
		return helpHint(msg)
	}
	// pflag's bad-value error wraps the parse error (e.g. strconv's).
	var ive *pflag.InvalidValueError
	if errors.As(err, &ive) && ive.GetFlag() != nil {
		return helpHint(invalidFlagValue(ive))
	}
	if errors.Unwrap(err) == nil {
		for _, t := range cobraErrors {
			m := t.re.FindStringSubmatch(msg)
			if m == nil {
				continue
			}
			// cobra.NoArgs reports extra args of a leaf command as an
			// unknown command; a leaf has no subcommands to name.
			if strings.HasPrefix(m[0], "unknown command") {
				if cmd != nil && !cmd.HasSubCommands() && cmd.CommandPath() == m[2] {
					return helpHint(fmt.Sprintf("%s 명령은 인자를 받지 않습니다: %q", cmd.CommandPath(), m[1]))
				}
				return t.fn(m)
			}
			return helpHint(t.fn(m))
		}
	}
	if errors.Is(err, fs.ErrPermission) {
		var pe *fs.PathError
		if errors.As(err, &pe) && !strings.Contains(msg, pe.Path) {
			msg += " (" + pe.Path + ")"
		}
		return msg + ". " + permissionHint
	}
	return msg
}
