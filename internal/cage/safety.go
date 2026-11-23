package cage

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sylvinus/agent-vm/internal/diagnostics"
	"github.com/sylvinus/agent-vm/internal/exitpolicy"
)

// SafetyPolicyVersion changes when the mandatory evidence contract changes.
// Reports authorize one running VM with one applied configuration.
const SafetyPolicyVersion = "cage-safety/3"
const SafetyReportLifetime = 24 * time.Hour

type CheckState = exitpolicy.State

const (
	CheckPassed  = exitpolicy.Passed
	CheckFailed  = exitpolicy.Failed
	CheckUnknown = exitpolicy.Unknown
)

type SafetyCheck struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	State     CheckState `json:"state"`
	Critical  bool       `json:"critical"`
	Evidence  string     `json:"evidence"`
	Remedy    string     `json:"remedy,omitempty"`
	CheckedAt time.Time  `json:"checked_at"`
}

type SafetyReport struct {
	Policy        string        `json:"policy"`
	ID            string        `json:"id"`
	RunID         string        `json:"run_id"`
	CheckID       string        `json:"check_id"`
	Configuration string        `json:"configuration"`
	CreatedAt     time.Time     `json:"created_at"`
	Checks        []SafetyCheck `json:"checks"`
}

var requiredSafetyChecks = [...]struct {
	id            string
	title         string
	fallbackTitle string
}{
	{id: "egress_policy", title: "环境外出站约束"},
	{id: "proxy_transport", title: "终端检测通道", fallbackTitle: "代理连接"},
	{id: "dns_transport", title: "DNS 与解析约束", fallbackTitle: "DNS 解析"},
	{id: "guest_settings", title: "系统时区与语言"},
	{id: "browser_settings", title: "浏览器时区与语言"},
	{id: "filesystem_boundary", title: "共享文件与宿主私有目录", fallbackTitle: "项目目录共享"},
	{id: "management_boundary", title: "宿主管理接口", fallbackTitle: "宿主管理接口隔离"},
	{id: "fail_closed", title: "代理故障关闭", fallbackTitle: "代理故障断网"},
	{id: "udp_policy", title: "UDP 出站约束"},
	{id: "ipv6_policy", title: "IPv6 出站约束"},
	{id: "exit_consistency", title: "出口符合已保存规则", fallbackTitle: "出口 IP 与地区"},
}

// NewRequiredSafetyChecks returns a fresh list of required checks awaiting evidence.
func NewRequiredSafetyChecks(checkedAt time.Time, unknownRemedy string) []SafetyCheck {
	checks := make([]SafetyCheck, 0, len(requiredSafetyChecks))
	for _, required := range requiredSafetyChecks {
		checks = append(checks, SafetyCheck{
			ID:        required.id,
			Title:     required.title,
			State:     CheckUnknown,
			Critical:  true,
			Evidence:  "尚未取得证据",
			Remedy:    unknownRemedy,
			CheckedAt: checkedAt,
		})
	}
	return checks
}

// Authorizes rejects missing, duplicate, unknown, stale or mismatched evidence.
// The required IDs are defined here, never supplied by the frontend or a provider.
func (r SafetyReport) Authorizes(runID, configuration string, now time.Time) error {
	if r.Policy != SafetyPolicyVersion || r.ID == "" || r.CheckID == "" || runID == "" || configuration == "" ||
		r.RunID != runID || r.Configuration != configuration {
		return errors.New("检测报告不属于当前环境配置，请重新检测")
	}
	if r.CreatedAt.IsZero() || r.CreatedAt.After(now.Add(time.Minute)) || !now.Before(r.CreatedAt.Add(SafetyReportLifetime)) {
		return errors.New("检测报告已过期，请重新检测")
	}
	seen := make(map[string]SafetyCheck, len(r.Checks))
	for _, check := range r.Checks {
		if _, duplicate := seen[check.ID]; duplicate {
			return errors.New("检测报告包含重复项目")
		}
		if check.State != CheckPassed && check.State != CheckFailed && check.State != CheckUnknown {
			return errors.New("检测状态无效")
		}
		seen[check.ID] = check
		if check.Critical && check.State != CheckPassed {
			state := "未通过"
			if check.State == CheckUnknown {
				state = "未能确认"
			}
			title := safetyCheckTitle(check)
			evidence := strings.TrimRight(diagnostics.Redact(check.Evidence), "。；;")
			if evidence == "" {
				evidence = "没有取得检测结果"
			}
			next := strings.TrimRight(diagnostics.Redact(check.Remedy), "。；;")
			if next == "" {
				next = "打开“检查清单”查看此项结果，重新检测；仍失败时在设置中导出诊断包"
			}
			return fmt.Errorf("联网检查未通过：%s%s。%s。%s。外网保持关闭。", title, state, evidence, next)
		}
	}
	for _, required := range requiredSafetyChecks {
		check, found := seen[required.id]
		if !found || !check.Critical || check.State != CheckPassed || check.Evidence == "" ||
			check.CheckedAt.Before(r.CreatedAt) || check.CheckedAt.After(now.Add(time.Minute)) {
			return fmt.Errorf("联网检查缺少有效证据：%s的记录缺失、过期或不完整。请重新检测；仍失败时在设置中导出诊断包。外网保持关闭。", safetyCheckTitle(SafetyCheck{ID: required.id}))
		}
	}
	return nil
}

func safetyCheckTitle(check SafetyCheck) string {
	if check.Title != "" && check.Title != check.ID {
		return check.Title
	}
	for _, required := range requiredSafetyChecks {
		if required.id != check.ID {
			continue
		}
		if required.fallbackTitle != "" {
			return required.fallbackTitle
		}
		return required.title
	}
	return "必需检测项目"
}
