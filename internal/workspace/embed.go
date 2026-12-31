// Package templates embeds the packaged CONTEXT and env templates.
package workspace

import _ "embed"

//go:embed CONTEXT.template.md
var contextTemplate string

//go:embed env.sample
var envSample string

// ContextTemplate returns the packaged CONTEXT.template.md text.
func ContextTemplate() string { return contextTemplate }

// EnvSample returns the packaged env.sample text.
func EnvSample() string { return envSample }
