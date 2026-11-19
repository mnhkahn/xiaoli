package runtime

import (
	"context"
	"strings"
	"testing"
)

func TestLocalTaskContractForErrorStack(t *testing.T) {
	contract, ok := localTaskContract("查看 New Relic 的错误堆栈")
	if !ok {
		t.Fatal("expected stack request to use local contract template")
	}
	if contract.Source != "template" || len(contract.Requirements) != 2 {
		t.Fatalf("contract = %#v", contract)
	}
}

func TestTaskContractRequiresRealToolEvidence(t *testing.T) {
	state := TaskContractState{Contract: TaskContract{Requirements: []CapabilityRequirement{
		{Capability: "observability.error_stack", Required: true},
		{Capability: "observability.error_context", Required: true},
	}}}
	state.mergeEvidence([]ToolEvidence{{Tool: "newrelic.query", Capabilities: []string{"observability.error_count"}}})
	missing := state.missing()
	if len(missing) != 2 {
		t.Fatalf("missing = %v, want both contract capabilities", missing)
	}
	state.mergeEvidence([]ToolEvidence{{Tool: "newrelic.query", Capabilities: []string{"observability.error_stack", "observability.error_context"}}})
	if missing := state.missing(); len(missing) != 0 {
		t.Fatalf("missing = %v, want none", missing)
	}
}

func TestCapabilitiesFromToolOutput(t *testing.T) {
	capabilities := capabilitiesFromToolOutput("newrelic.query", "{}", `{"errorStack":"at x","errorMessage":"boom","pageUrl":"/checkout"}`)
	joined := strings.Join(capabilities, ",")
	for _, want := range []string{"observability.error_stack", "observability.error_context"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("capabilities = %v, missing %s", capabilities, want)
		}
	}
}

func TestUnavailableFieldsAreVerifiedEvidence(t *testing.T) {
	state := TaskContractState{Contract: TaskContract{Requirements: []CapabilityRequirement{
		{Capability: "observability.error_stack", Required: true},
		{Capability: "observability.error_context", Required: true},
	}}}
	capabilities := capabilitiesFromToolOutput("newrelic.query", "{}", "errorStack, errorMessage, and pageUrl are unavailable")
	state.mergeEvidence([]ToolEvidence{{Tool: "newrelic.query", Capabilities: capabilities}})
	if missing := state.missing(); len(missing) != 0 {
		t.Fatalf("missing = %v, want unavailable fields to verify the contract", missing)
	}
}

func TestTaskContractStatePersistsLocally(t *testing.T) {
	memory := NewLocalMemory(Config{LocalDataDir: t.TempDir()})
	want := TaskContractState{Contract: conservativeTaskContract("开放任务"), Status: "active"}
	if err := memory.SaveTaskContractState(context.Background(), "session-1", want); err != nil {
		t.Fatalf("SaveTaskContractState() error = %v", err)
	}
	got, ok := memory.LoadTaskContractState(context.Background(), "session-1")
	if !ok || got.Contract.Source != "fallback" || got.Status != "active" {
		t.Fatalf("LoadTaskContractState() = %#v, %v", got, ok)
	}
}

func TestTaskContractStopMessage(t *testing.T) {
	got := taskContractStopMessage("已经完成", TaskContract{Verification: "必须取得页面错误上下文"})
	if !strings.Contains(got, "不将此标记为已完成") || !strings.Contains(got, "必须取得页面错误上下文") {
		t.Fatalf("stop message = %q", got)
	}
}

func TestTaskContractInstructionIsInternalAndUserTextStaysSeparate(t *testing.T) {
	instruction := taskContractExecutorInstruction(TaskContractState{Contract: conservativeTaskContract("分析路由")})
	for _, want := range []string{"内部执行控制", "最终回复必须面向用户", "不得提及合同"} {
		if !strings.Contains(instruction, want) {
			t.Fatalf("instruction = %q, missing %q", instruction, want)
		}
	}
	if strings.Contains(instruction, "用户请求：") {
		t.Fatalf("instruction must not contain user request: %q", instruction)
	}
}

func TestImageContractAcceptsReadOnlyInputWithoutExternalOperations(t *testing.T) {
	raw := `{"goal":"核对图片","requirements":[],"verification":"核对上传图片","risk":"read_only"}`
	for _, input := range []string{raw, "```json\n" + raw + "\n```"} {
		c, err := normalizeImageTaskContract(input, true)
		if err != nil {
			t.Fatal(err)
		}
		state := TaskContractState{Contract: c}
		if len(state.missing()) != 0 {
			t.Fatal("pure image analysis incorrectly requires external tools")
		}
	}
	if _, err := normalizeImageTaskContract(raw, false); err == nil {
		t.Fatal("legacy validation changed")
	}
	if _, err := normalizeImageTaskContract(`{"goal":"操作","requirements":[],"verification":"操作","risk":"write"}`, true); err == nil {
		t.Fatal("write evidence requirement weakened")
	}
}

func TestImageInputOnlyContractKeepsExternalTasksAndLegacyTools(t *testing.T) {
	c := TaskContract{Source: "planner", Risk: "read_only", Requirements: []CapabilityRequirement{{Capability: "input.analysis", Required: false}}}
	if !imageInputOnlyContract(true, c) || imageInputOnlyContract(false, c) {
		t.Fatal("input-only image decision incorrect")
	}
	c.Requirements[0].Required = true
	if imageInputOnlyContract(true, c) {
		t.Fatal("external tools disabled")
	}
	c.Requirements[0].Required = false
	c.Risk = "write"
	if imageInputOnlyContract(true, c) {
		t.Fatal("write task disabled")
	}
}
