package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const k8scurlUsage = `usage: txc k8scurl [flags] TARGET PATH [curl args...]
       txc k8scurl --hold [flags] TARGET

TARGET is svc/NAME (the default when no prefix is given), deploy/NAME, or
pod/NAME. PATH is the request path, e.g. /healthz or /metrics?verbose=1.

k8scurl runs "kubectl port-forward" to a local port, runs curl against
http://127.0.0.1:PORT/PATH with every argument after PATH, and tears the
forward down. curl's output and exit code pass through unchanged.

flags (must come before PATH):
  -n, --namespace NS    namespace (default: the current context's namespace)
      --context CTX      kubeconfig context
      --hold             keep the port-forward open in the foreground and print
                         its URL; no PATH or curl args. Press Ctrl-C to close it.
  -p, --port PORT        service or container port, by name or number; required
                         only when the target exposes more than one

Everything after PATH goes to curl, e.g. -H 'Accept: application/json', -i,
-f, -m 5, -d @body.json. txc's global -v is stripped from the arguments; to
pass curl its own -v, put it after --:

  txc k8scurl svc/api /healthz -- -v

The global -v/--verbose flag (or TXC_DEBUG=1) traces each step to stderr.`

type k8scurlOpts struct {
	namespace string
	context   string
	port      string
	hold      bool
	target    string
	path      string
	curlArgs  []string
}

// k8scurlSetupTimeout bounds the kubectl lookups and the wait for the
// port-forward to become ready, so a stuck cluster fails loudly instead of
// hanging. It does not bound the curl request; pass curl's own -m for that.
const k8scurlSetupTimeout = 30 * time.Second

// k8scurl port-forwards to an in-cluster Service, Deployment, or Pod and runs
// curl against the forwarded local port. It resolves the remote port from the
// target's spec (unless -p is given), lets kubectl pick a free local port, and
// exits with curl's exit code.
func k8scurl(args []string) (string, error) {
	o, help, err := parseK8scurlArgs(args)
	if err != nil {
		return "", err
	}
	if help {
		return k8scurlUsage, nil
	}
	debugf("parsed: target=%q path=%q namespace=%q context=%q port=%q curl args=%q",
		o.target, o.path, o.namespace, o.context, o.port, o.curlArgs)

	ctx, cancel := context.WithTimeout(context.Background(), k8scurlSetupTimeout)
	defer cancel()

	ns := o.namespace
	if ns == "" {
		debugf("no -n given; asking kubectl for the current context namespace")
		ns, err = currentNamespace(o.getArgs())
		if err != nil {
			return "", err
		}
	}
	debugf("namespace=%s", ns)

	getArgs := append(o.getArgs(), "-n", ns)
	kind, name := splitTarget(o.target)

	debugf("resolving remote port for %s/%s", kind, name)
	remotePort, err := resolveRemotePort(getArgs, kind, name, o.port)
	if err != nil {
		return "", err
	}
	debugf("remote port=%s", remotePort)

	fwdArgs := append(o.forwardArgs(), "-n", ns)
	localPort, stop, done, err := portForward(ctx, fwdArgs, kind+"/"+name, remotePort)
	if err != nil {
		return "", err
	}
	defer stop()
	debugf("forwarding 127.0.0.1:%d -> %s/%s:%s", localPort, kind, name, remotePort)

	if o.hold {
		return "", holdForward(localPort, kind+"/"+name, remotePort, done)
	}

	code, err := runCurl(curlArgs(localPort, o.path, o.curlArgs))
	stop() // os.Exit below skips the defer
	if err != nil {
		return "", err
	}
	if code != 0 {
		os.Exit(code)
	}
	return "", nil
}

// holdForward announces the forward and blocks until the user interrupts or
// kubectl exits on its own (e.g. the pod went away).
func holdForward(localPort int, target, remotePort string, done <-chan struct{}) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	fmt.Fprintf(os.Stderr, "forwarding http://127.0.0.1:%d -> %s:%s (Ctrl-C to stop)\n", localPort, target, remotePort)
	select {
	case <-ctx.Done():
		return nil
	case <-done:
		return fmt.Errorf("port-forward to %s exited", target)
	}
}

// getArgs are the kubectl flags for the read-only `get`/`config` calls that
// resolve the namespace and port.
func (o *k8scurlOpts) getArgs() []string {
	return append(o.forwardArgs(), "--request-timeout="+k8scurlSetupTimeout.String())
}

// forwardArgs are the kubectl flags safe to pass to `port-forward` (no
// --request-timeout, which would cut the forward off mid-request).
func (o *k8scurlOpts) forwardArgs() []string {
	var a []string
	if o.context != "" {
		a = append(a, "--context", o.context)
	}
	return a
}

// parseK8scurlArgs parses txc's own flags up to the two positionals (TARGET,
// PATH); everything after PATH is kept verbatim for curl, minus one leading
// "--" separator.
func parseK8scurlArgs(args []string) (*k8scurlOpts, bool, error) {
	o := &k8scurlOpts{}

	pos, tail, help, err := parseFlagsN(args, false, 2,
		strFlag(&o.namespace, "-n", "--namespace"),
		strFlag(&o.context, "--context"),
		strFlag(&o.port, "-p", "--port"),
		boolFlag(&o.hold, "--hold"),
	)
	if err != nil {
		return nil, false, err
	}
	if help {
		return nil, true, nil
	}
	if o.hold {
		if len(pos) != 1 || len(tail) > 0 {
			return nil, false, fmt.Errorf("--hold takes only TARGET (see -h)")
		}
		o.target = pos[0]
		return o, false, nil
	}
	if len(pos) < 2 {
		return nil, false, fmt.Errorf("need TARGET and PATH arguments (see -h)")
	}
	o.target, o.path = pos[0], pos[1]

	if len(tail) > 0 && tail[0] == "--" {
		tail = tail[1:]
	}
	if len(tail) > 0 {
		o.curlArgs = tail
	}
	return o, false, nil
}

// curlArgs builds curl's argument list: the user's flags followed by the URL
// on the forwarded local port.
func curlArgs(localPort int, path string, extra []string) []string {
	u := fmt.Sprintf("http://127.0.0.1:%d/%s", localPort, strings.TrimLeft(path, "/"))
	return append(append([]string{}, extra...), u)
}

// runCurl execs curl with the given args and inherited stdio, returning its
// exit code. A non-zero exit is not an error; only a failure to start or wait
// for the process is.
func runCurl(args []string) (int, error) {
	debugf("curl %s", strings.Join(args, " "))
	cmd := exec.Command("curl", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode(), nil
	}
	return 0, fmt.Errorf("running curl: %w", err)
}

// splitTarget parses a "kind/name" target, defaulting to a Service when the
// kind prefix is omitted, and normalises the kind to its plural form.
func splitTarget(t string) (kind, name string) {
	k, n, ok := strings.Cut(t, "/")
	if !ok {
		return "services", t
	}
	switch k {
	case "svc", "service", "services":
		return "services", n
	case "deploy", "deployment", "deployments":
		return "deployments", n
	case "po", "pod", "pods":
		return "pods", n
	default:
		return k, n
	}
}

// resolveRemotePort returns the port to forward to: the explicit -p value if
// given, otherwise the sole port declared on the target, otherwise an error
// naming the candidates.
func resolveRemotePort(getArgs []string, kind, name, explicit string) (string, error) {
	var singular string
	switch kind {
	case "services":
		singular = "service"
	case "deployments":
		singular = "deployment"
	case "pods":
		singular = "pod"
	default:
		return "", fmt.Errorf("unsupported target kind %q (use svc/, deploy/, or pod/)", kind)
	}

	obj, err := getJSON(getArgs, singular, name)
	if err != nil {
		return "", err
	}

	var choices []portChoice
	switch kind {
	case "services":
		choices = toPortChoices(dig(obj, "spec", "ports"))
	case "pods":
		choices = containerPortChoices(obj)
	case "deployments":
		choices = containerPortChoices(dig(obj, "spec", "template"))
	}
	return pickPort(singular+" "+name, choices, explicit)
}

// portChoice is one candidate port discovered on a Service or container.
type portChoice struct {
	name   string
	number int64
}

// ref is the token handed to kubectl port-forward. A numeric port is the most
// portable, so it wins over the name when both are known.
func (p portChoice) ref() string {
	if p.number > 0 {
		return strconv.FormatInt(p.number, 10)
	}
	return p.name
}

func (p portChoice) String() string {
	if p.name != "" && p.number > 0 {
		return fmt.Sprintf("%s (%d)", p.name, p.number)
	}
	if p.name != "" {
		return p.name
	}
	return strconv.FormatInt(p.number, 10)
}

// toPortChoices reads a list of Service `spec.ports` or container `ports`
// entries (`port` or `containerPort`, plus optional `name`).
func toPortChoices(raw any) []portChoice {
	list, _ := raw.([]any)
	var cs []portChoice
	for _, r := range list {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		var pc portChoice
		if s, ok := m["name"].(string); ok {
			pc.name = s
		}
		switch {
		case isNumber(m["port"]):
			pc.number = toInt64(m["port"])
		case isNumber(m["containerPort"]):
			pc.number = toInt64(m["containerPort"])
		}
		if pc.number == 0 && pc.name == "" {
			continue
		}
		cs = append(cs, pc)
	}
	return cs
}

// containerPortChoices collects every declared container port from a pod-like
// object (a Pod, or a Deployment's `spec.template`).
func containerPortChoices(podish any) []portChoice {
	containers, _ := dig(podish, "spec", "containers").([]any)
	var raw []any
	for _, c := range containers {
		m, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if ps, ok := m["ports"].([]any); ok {
			raw = append(raw, ps...)
		}
	}
	return toPortChoices(raw)
}

// pickPort returns the explicit port if given, the sole discovered port if
// there is exactly one, or an error naming the candidates otherwise.
func pickPort(what string, choices []portChoice, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	switch len(choices) {
	case 0:
		return "", fmt.Errorf("%s declares no ports; pass --port", what)
	case 1:
		return choices[0].ref(), nil
	default:
		names := make([]string, len(choices))
		for i, c := range choices {
			names[i] = c.String()
		}
		sort.Strings(names)
		return "", fmt.Errorf("%s exposes multiple ports (%s); pass --port", what, strings.Join(names, ", "))
	}
}

var forwardingLineRe = regexp.MustCompile(`127\.0\.0\.1:(\d+)`)

// portForward starts `kubectl port-forward <target> :<remotePort>` in the
// background, waits for it to report the local port it bound, and returns that
// port plus a stop func that kills the forward. It fails if the forward exits
// or the context is cancelled before it is ready; ctx only bounds that wait,
// not the forward's lifetime.
func portForward(ctx context.Context, fwdArgs []string, target, remotePort string) (int, func(), <-chan struct{}, error) {
	args := append([]string{}, fwdArgs...)
	args = append(args, "port-forward", target, ":"+remotePort)
	debugf("kubectl %s", strings.Join(args, " "))

	cmd := exec.Command("kubectl", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, nil, nil, err
	}
	var stderr bytes.Buffer
	if verbose {
		cmd.Stderr = io.MultiWriter(&stderr, os.Stderr)
	} else {
		cmd.Stderr = &stderr
	}
	if err := cmd.Start(); err != nil {
		return 0, nil, nil, fmt.Errorf("kubectl port-forward: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	stop := func() {
		_ = cmd.Process.Kill()
		<-done
	}

	type result struct {
		port int
		err  error
	}
	ready := make(chan result, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			debugf("  port-forward: %s", line)
			if m := forwardingLineRe.FindStringSubmatch(line); m != nil {
				p, _ := strconv.Atoi(m[1])
				ready <- result{port: p}
				return
			}
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" && sc.Err() != nil {
			msg = sc.Err().Error()
		}
		ready <- result{err: fmt.Errorf("port-forward exited before it was ready: %s", msg)}
	}()

	select {
	case <-ctx.Done():
		stop()
		return 0, nil, nil, fmt.Errorf("port-forward: %w", ctx.Err())
	case r := <-ready:
		if r.err != nil {
			stop()
			return 0, nil, nil, r.err
		}
		return r.port, stop, done, nil
	}
}

// currentNamespace asks kubectl for the namespace of the active context,
// falling back to "default" when the context does not set one.
func currentNamespace(getArgs []string) (string, error) {
	args := append([]string{}, getArgs...)
	args = append(args, "config", "view", "--minify", "-o", "jsonpath={..namespace}")
	out, err := runKubectl(args)
	if err != nil {
		return "", err
	}
	if ns := strings.TrimSpace(string(out)); ns != "" {
		return ns, nil
	}
	return "default", nil
}

// getJSON runs `kubectl get <kind> <name> -o json` and decodes it.
func getJSON(getArgs []string, kind, name string) (map[string]any, error) {
	args := append([]string{}, getArgs...)
	args = append(args, "get", kind, name, "-o", "json")
	out, err := runKubectl(args)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		return nil, fmt.Errorf("parsing %s/%s: %w", kind, name, err)
	}
	return m, nil
}

// runKubectl executes kubectl and returns stdout. On failure it surfaces
// kubectl's own stderr message when there is one. In verbose mode it logs the
// command and its duration.
func runKubectl(args []string) ([]byte, error) {
	debugf("kubectl %s", strings.Join(args, " "))

	cmd := exec.Command("kubectl", args...)
	var stderr bytes.Buffer
	if verbose {
		cmd.Stderr = io.MultiWriter(&stderr, os.Stderr)
	} else {
		cmd.Stderr = &stderr
	}

	start := time.Now()
	out, err := cmd.Output()
	debugf("  -> %s, %d bytes stdout, err=%v", time.Since(start).Round(time.Millisecond), len(out), err)

	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%s", msg)
		}
		return nil, fmt.Errorf("kubectl: %w", err)
	}
	return out, nil
}

// dig walks nested map[string]any values, returning nil if any hop is missing
// or not a map.
func dig(m any, keys ...string) any {
	cur := m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func isNumber(v any) bool {
	switch v.(type) {
	case float64, json.Number:
		return true
	default:
		return false
	}
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	default:
		return 0
	}
}
