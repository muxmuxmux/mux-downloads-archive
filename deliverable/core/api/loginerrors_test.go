package api

import (
	"context"
	"os"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
)

// fakeTokenLogin shows the same token step again after each submit, the first time with a problem
// put before the instructions and the second time unchanged, like a network that gives no reason.
type fakeTokenLogin struct{ submits int }

const fakeTokenInstructions = "Paste a token."

func (f *fakeTokenLogin) step(ins string) *bridgev2.LoginStep {
	return &bridgev2.LoginStep{Type: bridgev2.LoginStepTypeUserInput, StepID: "token", Instructions: ins,
		UserInputParams: &bridgev2.LoginUserInputParams{Fields: []bridgev2.LoginInputDataField{{Type: bridgev2.LoginInputFieldTypeToken, ID: "token", Name: "Token"}}}}
}

func (f *fakeTokenLogin) Start(context.Context) (*bridgev2.LoginStep, error) {
	return f.step(fakeTokenInstructions), nil
}

func (f *fakeTokenLogin) Cancel() {}

func (f *fakeTokenLogin) SubmitUserInput(context.Context, map[string]string) (*bridgev2.LoginStep, error) {
	f.submits++
	if f.submits == 1 {
		return f.step("That token was refused (401).\n\n" + fakeTokenInstructions), nil
	}
	return f.step(fakeTokenInstructions), nil
}

func TestRepeatedLoginStepIsReported(t *testing.T) {
	t.Setenv("TMPDIR", os.Getenv("TMPDIR"))
	t.Setenv("HOME", os.Getenv("HOME"))
	core, err := New(Config{DataDir: t.TempDir(), LogLevel: "warn", Networks: []string{"linkedin"}})
	if err != nil {
		t.Fatal(err)
	}
	defer core.Shutdown()
	resp, err := core.startLoginSession("fake", &fakeTokenLogin{}, core.ctx, true, nil)
	if err != nil || resp.Repeated {
		t.Fatalf("start: %+v %v", resp, err)
	}
	first, err := core.loginSubmit(resp.LoginID, "token", map[string]string{"token": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if !first.Repeated || first.Error != "That token was refused (401)." {
		t.Errorf("first repeat: repeated=%v error=%q", first.Repeated, first.Error)
	}
	second, err := core.loginSubmit(resp.LoginID, "token", map[string]string{"token": "y"})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Repeated || second.Error != "" {
		t.Errorf("a repeat without a reason: repeated=%v error=%q", second.Repeated, second.Error)
	}
}

func TestStepProblem(t *testing.T) {
	for _, c := range []struct{ old, cur, want string }{
		{"Enter it.", "Enter it.", ""},
		{"Enter it.", "Wrong code.\n\nEnter it.", "Wrong code."},
		{"Enter it.", "Enter it. Wrong code.", "Wrong code."},
		{"Enter it.", "Something else.", "Something else."},
		{"", "Wrong.", "Wrong."},
		{"Wrong code.\n\nEnter it.", "Enter it.", ""},
	} {
		if got := stepProblem(c.old, c.cur); got != c.want {
			t.Errorf("stepProblem(%q, %q) = %q, want %q", c.old, c.cur, got, c.want)
		}
	}
}
