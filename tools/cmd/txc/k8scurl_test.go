package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestParseK8scurlArgs(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want k8scurlOpts
	}{
		{
			name: "minimal",
			args: []string{"svc/api", "/healthz"},
			want: k8scurlOpts{target: "svc/api", path: "/healthz"},
		},
		{
			name: "flags separate",
			args: []string{"-n", "prod", "--context", "kind-dev", "-p", "http", "deploy/api", "/metrics"},
			want: k8scurlOpts{target: "deploy/api", path: "/metrics", namespace: "prod", context: "kind-dev", port: "http"},
		},
		{
			name: "flags equals",
			args: []string{"--namespace=prod", "-p=8080", "api", "/x"},
			want: k8scurlOpts{target: "api", path: "/x", namespace: "prod", port: "8080"},
		},
		{
			name: "flags between positionals",
			args: []string{"pod/api-abc", "-n", "prod", "/debug/pprof"},
			want: k8scurlOpts{target: "pod/api-abc", path: "/debug/pprof", namespace: "prod"},
		},
		{
			name: "everything after PATH goes to curl",
			args: []string{"svc/api", "/submit", "-H", "X-A: 1", "-n", "-d", "@body.json", "extra"},
			want: k8scurlOpts{target: "svc/api", path: "/submit",
				curlArgs: []string{"-H", "X-A: 1", "-n", "-d", "@body.json", "extra"}},
		},
		{
			name: "leading -- after PATH is dropped",
			args: []string{"svc/api", "/x", "--", "-v", "--", "y"},
			want: k8scurlOpts{target: "svc/api", path: "/x", curlArgs: []string{"-v", "--", "y"}},
		},
		{
			name: "-- before positionals",
			args: []string{"-n", "prod", "--", "svc/api", "/x", "-i"},
			want: k8scurlOpts{target: "svc/api", path: "/x", namespace: "prod", curlArgs: []string{"-i"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, help, err := parseK8scurlArgs(tc.args)
			if err != nil {
				t.Fatalf("err: %v", err)
			}
			if help {
				t.Fatal("unexpected help")
			}
			if !reflect.DeepEqual(*o, tc.want) {
				t.Errorf("got  %+v\nwant %+v", *o, tc.want)
			}
		})
	}
}

func TestParseK8scurlArgsErrors(t *testing.T) {
	cases := [][]string{
		{"svc/api"},                  // missing PATH
		{"svc/api", "-n"},            // dangling flag value
		{"--bogus", "svc/api", "/x"}, // unknown flag
	}
	for _, args := range cases {
		if _, _, err := parseK8scurlArgs(args); err == nil {
			t.Errorf("parseK8scurlArgs(%q): expected error", args)
		}
	}
}

func TestParseK8scurlArgsHelp(t *testing.T) {
	if _, help, _ := parseK8scurlArgs([]string{"-h"}); !help {
		t.Error("expected help for -h")
	}
	// After PATH, -h belongs to curl.
	if o, help, err := parseK8scurlArgs([]string{"svc/api", "/x", "-h"}); err != nil || help ||
		!reflect.DeepEqual(o.curlArgs, []string{"-h"}) {
		t.Errorf("trailing -h: help=%v err=%v", help, err)
	}
}

func TestK8scurlArgSplits(t *testing.T) {
	o := &k8scurlOpts{context: "kind-dev"}

	// Read-only kubectl calls carry the request timeout...
	if got := o.getArgs(); !reflect.DeepEqual(
		got, []string{"--context", "kind-dev", "--request-timeout=30s"}) {
		t.Errorf("getArgs = %q", got)
	}
	// ...but port-forward must not, or it would be cut off mid-request.
	if got := o.forwardArgs(); !reflect.DeepEqual(got, []string{"--context", "kind-dev"}) {
		t.Errorf("forwardArgs = %q", got)
	}
}

func TestCurlArgs(t *testing.T) {
	got := curlArgs(4321, "/submit?x=1", []string{"-H", "X-A: 1"})
	want := []string{"-H", "X-A: 1", "http://127.0.0.1:4321/submit?x=1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("curlArgs = %q, want %q", got, want)
	}
	if got := curlArgs(80, "healthz", nil); !reflect.DeepEqual(got, []string{"http://127.0.0.1:80/healthz"}) {
		t.Errorf("curlArgs no slash = %q", got)
	}
}

func TestSplitTarget(t *testing.T) {
	cases := []struct{ in, kind, name string }{
		{"api", "services", "api"},
		{"svc/api", "services", "api"},
		{"service/api", "services", "api"},
		{"deploy/api", "deployments", "api"},
		{"deployment/api", "deployments", "api"},
		{"po/api-abc", "pods", "api-abc"},
		{"pod/api-abc", "pods", "api-abc"},
		{"job/thing", "job", "thing"},
	}
	for _, tc := range cases {
		k, n := splitTarget(tc.in)
		if k != tc.kind || n != tc.name {
			t.Errorf("splitTarget(%q) = (%q, %q), want (%q, %q)", tc.in, k, n, tc.kind, tc.name)
		}
	}
}

func TestPickPort(t *testing.T) {
	one := []portChoice{{name: "http", number: 8080}}
	many := []portChoice{{name: "http", number: 8080}, {name: "grpc", number: 9090}}

	if got, err := pickPort("svc x", one, ""); err != nil || got != "8080" {
		t.Errorf("single port: got %q err %v", got, err)
	}
	if got, err := pickPort("svc x", many, "grpc"); err != nil || got != "grpc" {
		t.Errorf("explicit overrides: got %q err %v", got, err)
	}
	if _, err := pickPort("svc x", many, ""); err == nil {
		t.Error("ambiguous ports: expected error")
	}
	if _, err := pickPort("svc x", nil, ""); err == nil {
		t.Error("no ports: expected error")
	}
}

func TestToPortChoices(t *testing.T) {
	var svcPorts any
	if err := json.Unmarshal([]byte(`[{"name":"http","port":80,"targetPort":8080},{"port":443}]`), &svcPorts); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := toPortChoices(svcPorts)
	want := []portChoice{{name: "http", number: 80}, {number: 443}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("toPortChoices = %+v, want %+v", got, want)
	}
}

func TestContainerPortChoices(t *testing.T) {
	var tmpl any
	if err := json.Unmarshal([]byte(`{
		"spec": {"containers": [
			{"name": "app", "ports": [{"name": "http", "containerPort": 8080}]},
			{"name": "sidecar", "ports": [{"containerPort": 9090}]}
		]}
	}`), &tmpl); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := containerPortChoices(tmpl)
	want := []portChoice{{name: "http", number: 8080}, {number: 9090}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("containerPortChoices = %+v, want %+v", got, want)
	}
}

func TestDig(t *testing.T) {
	var obj any
	if err := json.Unmarshal([]byte(`{"spec":{"selector":{"matchLabels":{"app":"api"}}}}`), &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got, ok := dig(obj, "spec", "selector", "matchLabels").(map[string]any)
	if !ok || got["app"] != "api" {
		t.Errorf("dig matchLabels = %+v (ok=%v)", got, ok)
	}
	if dig(obj, "spec", "nope", "x") != nil {
		t.Error("missing hop should be nil")
	}
}
