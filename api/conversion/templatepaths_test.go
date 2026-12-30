package conversion

import "testing"

func TestRewriteTemplatePaths(t *testing.T) {
	cases := []struct {
		name, in, want string
		problems       int
	}{
		{"template map", "{{ .workflow.spec.globals.templateMap.x }}", "{{ .workflow.spec.vars.x }}", 0},
		{"globals env and volumes", "{{ .workflow.spec.globals.env.A }} {{ .workflow.spec.globals.volumes }}", "{{ .workflow.spec.env.A }} {{ .workflow.spec.volumes }}", 0},
		{"arch", "{{ .hardware.spec.arch }}", "{{ .hardware.spec.platform.arch }}", 0},
		{"agent id", "{{ .hardware.spec.agentID }}", "{{ .hardware.spec.agent.id }}", 0},
		{"instance", "{{ .hardware.spec.instance.userdata }}|{{ .hardware.spec.instance.vendordata }}|{{ .hardware.spec.instance.metadata }}", "{{ .hardware.spec.instance.userData }}|{{ .hardware.spec.instance.vendorData }}|{{ .hardware.spec.instance.metaData }}", 0},
		{"instance vars and osie", "{{ .hardware.spec.instance.vars.k }} {{ .hardware.spec.instance.osie.kernelURL }}", "{{ .hardware.spec.vars.k }} {{ .hardware.spec.osie.kernelURL }}", 0},
		{"bmc", "{{ .hardware.spec.bmc.connection.host }} {{ .hardware.spec.bmc.bootMode }}", "{{ .hardware.spec.bmc.host }} {{ .hardware.spec.platform.firmware }}", 0},
		{"credentials", "{{ .hardware.spec.bmc.connection.credentialsRef.name }}", "{{ .hardware.spec.bmc.credentialsSecretRef.name }}", 0},
		{"per interface", "{{ .hardware.spec.networkInterfaces.m.ipam.ipv4.hostname }} {{ .hardware.spec.networkInterfaces.m.ipam.ipv6.vlanID }} {{ .hardware.spec.networkInterfaces.m.netboot.rpi.serialNum }}", "{{ .hardware.spec.networkInterfaces.m.ipam.hostname }} {{ .hardware.spec.networkInterfaces.m.ipam.vlanID }} {{ .hardware.spec.networkInterfaces.m.netboot.rpi.serialNumber }}", 0},
		{"unmoved paths", "{{ .hardware.spec.instance.lookupID }} {{ .hardware.spec.networkInterfaces.m.ipam.ipv4.address }}", "{{ .hardware.spec.instance.lookupID }} {{ .hardware.spec.networkInterfaces.m.ipam.ipv4.address }}", 0},
		{"in pipelines and variables", `{{ with $x := .hardware.spec.arch }}{{ $x | printf "%s" }}{{ end }}{{- if eq .hardware.spec.arch "amd64" -}}a{{- end }}`, `{{ with $x := .hardware.spec.platform.arch }}{{ $x | printf "%s" }}{{ end }}{{- if eq .hardware.spec.platform.arch "amd64" -}}a{{- end }}`, 0},
		{"text outside actions", "echo .hardware.spec.arch {{ .hardware.spec.arch }}", "echo .hardware.spec.arch {{ .hardware.spec.platform.arch }}", 0},
		{"functions the engine adds", `{{ .hardware.spec.arch | toYaml | nindent 2 }}`, `{{ .hardware.spec.platform.arch | toYaml | nindent 2 }}`, 0},
		{"no templates", "plain text", "plain text", 0},
		{"dynamic path", `{{ index .hardware.spec.instance "userdata" }}`, `{{ index .hardware.spec.instance "userdata" }}`, 1},
		{"dynamic path in a chain", `{{ (index .hardware.spec.networkInterfaces "m").ipam.ipv4.hostname }}`, `{{ (index .hardware.spec.networkInterfaces "m").ipam.ipv4.hostname }}`, 1},
		{"range over a moved subtree", `{{ range $m, $i := .hardware.spec.networkInterfaces }}{{ $i.ipam.ipv4.hostname }}{{ end }}`, `{{ range $m, $i := .hardware.spec.networkInterfaces }}{{ $i.ipam.ipv4.hostname }}{{ end }}`, 1},
		{"index that stays valid", `{{ index .hardware.spec.vars "k" }}`, `{{ index .hardware.spec.vars "k" }}`, 0},
		{"no equivalent", `{{ .hardware.spec.bmc.connection.insecureTLS }}`, `{{ .hardware.spec.bmc.connection.insecureTLS }}`, 1},
		{"reference namespace", `{{ .hardware.spec.references.cfg.namespace }}`, `{{ .hardware.spec.references.cfg.namespace }}`, 1},
		{"root used as a whole", `{{ toYaml .hardware }}{{ with .workflow }}{{ .spec.globals.templateMap.x }}{{ end }}`, `{{ toYaml .hardware }}{{ with .workflow }}{{ .spec.globals.templateMap.x }}{{ end }}`, 2},
		{"dig", `{{ dig "spec" "instance" "userdata" "" .hardware }}`, `{{ dig "spec" "instance" "userData" "" .hardware }}`, 0},
		{"dig into more keys", `{{ dig "spec" "agentID" "" .hardware }}`, `{{ dig "spec" "agent" "id" "" .hardware }}`, 0},
		{"dig into fewer keys", `{{ dig "spec" "globals" "templateMap" "device_1" "" .workflow }}`, `{{ dig "spec" "vars" "device_1" "" .workflow }}`, 0},
		{"dig below a chain", `{{ dig "connection" "host" "" .hardware.spec.bmc }}`, `{{ dig "host" "" .hardware.spec.bmc }}`, 0},
		{"dig on a moved chain", `{{ dig "host" "" .hardware.spec.bmc.connection }}`, `{{ dig "host" "" .hardware.spec.bmc }}`, 0},
		{"dig on the root variable", `{{ dig "spec" "arch" "x" $.hardware }}`, `{{ dig "spec" "platform" "arch" "x" $.hardware }}`, 0},
		{"dig that stays valid", `{{ dig "spec" "instance" "lookupID" "" .hardware }}`, `{{ dig "spec" "instance" "lookupID" "" .hardware }}`, 0},
		{"dig on other data", `{{ $x := .y }}{{ dig "a" "b" "" $x }}`, `{{ $x := .y }}{{ dig "a" "b" "" $x }}`, 0},
		{"dig with a key that is not literal", `{{ $k := "arch" }}{{ dig "spec" $k "" .hardware }}`, `{{ $k := "arch" }}{{ dig "spec" $k "" .hardware }}`, 1},
		{"dig without an equivalent", `{{ dig "spec" "bmc" "connection" "insecureTLS" false .hardware }}`, `{{ dig "spec" "bmc" "connection" "insecureTLS" false .hardware }}`, 1},
		{"dig whose keys would vanish", `{{ dig "connection" "" .hardware.spec.bmc }}`, `{{ dig "connection" "" .hardware.spec.bmc }}`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, problems, err := RewriteTemplatePaths(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
			if len(problems) != tc.problems {
				t.Errorf("problems = %v, want %d", problems, tc.problems)
			}
		})
	}

	t.Run("IsTemplate", func(t *testing.T) {
		for in, want := range map[string]bool{
			"plain text":                         false,
			"{{ .hardware.spec.arch }}":          true,
			"{{ v1['local-hostname'] }}":         false,
			"{{ .hardware.spec.arch ":            false,
			"{{ .hardware.spec.arch | toYaml }}": true,
		} {
			if got := IsTemplate(in); got != want {
				t.Errorf("IsTemplate(%q) = %v", in, got)
			}
		}
	})

	t.Run("text that is not a template is left alone", func(t *testing.T) {
		in := "{{ .hardware.spec.arch "
		got, problems, err := RewriteTemplatePaths(in)
		if err != nil || got != in || len(problems) != 1 {
			t.Errorf("got %q problems = %v err = %v", got, problems, err)
		}
	})
}
