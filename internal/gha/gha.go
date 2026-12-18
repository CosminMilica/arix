// Package gha writes GitHub Actions annotations, outputs and step summaries, and plain text elsewhere.
package gha

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func InActions() bool {
	return os.Getenv("GITHUB_ACTIONS") == "true"
}

func Errorf(w io.Writer, format string, args ...any) {
	annotate(w, "error", fmt.Sprintf(format, args...))
}

func Noticef(w io.Writer, format string, args ...any) {
	annotate(w, "notice", fmt.Sprintf(format, args...))
}

func annotate(w io.Writer, level, msg string) {
	if InActions() {
		msg = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A").Replace(msg)
		fmt.Fprintf(w, "::%s::%s\n", level, msg)
		return
	}
	fmt.Fprintf(w, "%s: %s\n", level, msg)
}

// Annotate marks a line of a file in the pull request; outside Actions it does nothing.
func Annotate(w io.Writer, level, file string, line int, title, msg string) {
	if !InActions() {
		return
	}
	prop := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C")
	data := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	fmt.Fprintf(w, "::%s file=%s,line=%d,title=%s::%s\n", level, prop.Replace(file), line, prop.Replace(title), data.Replace(msg))
}

// SetOutput appends name=value to $GITHUB_OUTPUT; outside Actions it does nothing.
func SetOutput(name, value string) error {
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("output %s: multi-line values are not supported", name)
	}
	return appendEnvFile("GITHUB_OUTPUT", name+"="+value+"\n")
}

// Summary appends markdown to $GITHUB_STEP_SUMMARY; outside Actions it does nothing.
func Summary(markdown string) error {
	return appendEnvFile("GITHUB_STEP_SUMMARY", markdown)
}

// AddPath prepends dir to PATH for the following steps; outside Actions it does nothing.
func AddPath(dir string) error {
	return appendEnvFile("GITHUB_PATH", dir+"\n")
}

func appendEnvFile(env, content string) error {
	path := os.Getenv(env)
	if path == "" {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
