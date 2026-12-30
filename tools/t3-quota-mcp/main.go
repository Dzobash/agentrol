// Command t3-quota-mcp is an on-demand multi-harness quota & usage inspector
// for T3 Code.
//
// It runs ONLY on demand (no daemon, no cron, no polling loop):
//
//	CLI mode:       t3-quota-mcp [--provider all] [--no-live-probe] [--compact]
//	MCP stdio mode: t3-quota-mcp --mcp [--no-live-probe]
//	Hook mode:      t3-quota-mcp --start-check claude [--no-live-probe]
//
// Safety & privacy invariants:
//  1. Never reads, parses, logs, or transmits auth/credential/secret files
//     (~/.claude/.credentials.json, ~/.codex/auth.json, keychains,
//     ~/.t3/caches/acp-auth-*.json, or T3 cache `auth` blocks).
//  2. Opens all SQLite databases strictly read-only (mode=ro + query_only).
//  3. Never polls Anthropic's rate-limited /api/oauth/usage endpoint; reads
//     T3 Code's local ~/.t3/caches/claudeAgent.json snapshot instead.
//  4. flock-protected on-disk TTL cache (300s hard floor between vendor CLI
//     probes) and a 15-minute backoff circuit breaker on probe errors.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"math"
	"os"
	"strings"
	"time"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(argv []string) int {
	if len(argv) > 0 {
		switch argv[0] {
		case "status", "doctor", "starts":
			return routeCommand(argv)
		case "mistral", "override", "floor", "cap":
			if argv[0] == "mistral" && len(argv) == 1 {
				return mistralCommand(nil, time.Now(), os.Stdout)
			}
			if os.Getenv("T3CODE_THREAD_ID") != "" {
				fmt.Fprintln(os.Stderr, "Owner only. Run this command outside T3 Code.")
				return 2
			}
			if argv[0] == "override" && len(argv) == 2 {
				return routeCommand(argv)
			}
			if argv[0] == "mistral" {
				return manualCommand(argv[1:])
			}
			if err := settingsCommand(argv); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 1
			}
			return 0
		}
	}
	fs := flag.NewFlagSet("t3-quota-mcp", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: t3-quota-mcp [flags]\n\n"+
			"On-demand multi-harness quota & usage inspector for T3 Code.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	mcp := fs.Bool("mcp", false, "Run as an MCP JSON-RPC 2.0 server over stdio")
	provider := fs.String("provider", "all",
		"Inspect a single provider or all ("+strings.Join(append([]string{"all"}, SupportedProviders...), ", ")+")")
	recommend := fs.Bool("recommend", false, "Output ranked provider routing recommendation instead of full snapshot")
	minRemaining := fs.Float64("min-remaining", defaultMinRemaining, "Minimum remaining % threshold for --recommend")
	dispatch := fs.Bool("dispatch", false, "Output the dispatch gate (which providers may start a NEW task)")
	sessionMin := fs.Float64("session-min", 0, "--dispatch: new tasks need MORE than this % left in the 5h session window")
	weeklyMin := fs.Float64("weekly-min", 0, "--dispatch: new tasks need MORE than this % left in the weekly window")
	detail := fs.Bool("detail", false, "--dispatch: include per-target window details")
	startCheck := fs.String("start-check", "", "Run as a hook before a tool call of this agent tool (claude, codex, antigravity, vibe, cursor, grok, muse) and refuse a start on a subscription that is too low")
	noLiveProbe := fs.Bool("no-live-probe", false, "Strictly offline: read local disk caches/SQLite only; never call vendor CLIs")
	compact := fs.Bool("compact", false, "Emit single-line compact JSON instead of pretty-printed JSON")
	version := fs.Bool("version", false, "Print version and exit")
	route := fs.Bool("route", false, "With --start-check: also choose plan and model from the JOB line")

	if err := fs.Parse(argv); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "t3-quota-mcp: unexpected arguments: %v\n", fs.Args())
		return 2
	}
	if *route && *startCheck == "" {
		fmt.Fprintln(os.Stderr, "--route requires --start-check TOOL")
		return 2
	}
	if *version {
		fmt.Printf("%s %s\n", ServerName, ServerVersion)
		return 0
	}

	if *startCheck != "" {
		if *route {
			return runRouteCheck(*startCheck, os.Stdin, os.Stdout, routeTimeout)
		}
		return runStartCheck(*startCheck, os.Stdin, os.Stdout, !*noLiveProbe)
	}

	if *mcp {
		out := bufio.NewWriter(os.Stdout)
		if err := serveMCPStdioWithProbe(os.Stdin, out, !*noLiveProbe); err != nil {
			fmt.Fprintf(os.Stderr, "t3-quota-mcp: %v\n", err)
			return 1
		}
		return 0
	}

	var targets []string
	switch {
	case *provider == "all":
		targets = SupportedProviders
	case isSupported(*provider):
		targets = []string{*provider}
	default:
		fmt.Fprintf(os.Stderr, "t3-quota-mcp: invalid --provider %q (choose from all, %s)\n",
			*provider, strings.Join(SupportedProviders, ", "))
		return 2
	}

	report, err := collectQuotas(targets, !*noLiveProbe, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "t3-quota-mcp: %v\n", err)
		return 1
	}
	var output any = report
	switch {
	case *dispatch:
		if math.IsNaN(*sessionMin) || math.IsNaN(*weeklyMin) || math.IsInf(*sessionMin, 0) || math.IsInf(*weeklyMin, 0) {
			fmt.Fprintln(os.Stderr, "Invalid dispatch threshold.")
			return 2
		}
		d := buildDispatchReport(report, *sessionMin, *weeklyMin, *detail)
		if d.Error != "" {
			fmt.Fprintln(os.Stderr, d.Error)
			return 1
		}
		output = d
	case *recommend:
		output = buildRoutingRecommendation(report, *minRemaining)
	}
	data, err := marshalOutput(output, *compact)
	if err != nil {
		fmt.Fprintf(os.Stderr, "t3-quota-mcp: %v\n", err)
		return 1
	}
	os.Stdout.Write(append(data, '\n'))
	return 0
}
