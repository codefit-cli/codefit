package typescript

import (
	"github.com/codefit-cli/codefit/internal/core/surface"
	"github.com/codefit-cli/codefit/internal/providers"
)

// Capability declares what the TypeScript provider implements. Security is
// Enumerable:true — its 9 rule IDs are the exact set loaded by
// ruleengine.LoadFS(rules.FS, "typescript/security") (securityRules, above),
// so Control A (capability_test.go's set-equality test) checks Declared
// against the real loader, not a copy. Practices declares the ids of the
// hand-written checks in practiceChecks (practices.go, ADR 0105), with
// Enumerable:false — there is no loader to enumerate (ADR 0066); the practices
// twin of Control A (TestPracticesCheckTable_EqualsTheDeclaration) and the
// run-time lock in codefit-check-practices ground the ids. Its Limits cite the
// rules' limit consts by reference (practices_rules.go). Surface lists all four categories
// this provider's surfaceQueries() run (idor, authz, overfetch, nplus1).
// CoverageManifest is true: the provider implements CoverageManifest()
// (coverage.go).
func (*Provider) Capability() providers.Capability {
	return providers.Capability{
		Security: providers.RuleSet{
			Declared: []string{
				"SEC-001", "SEC-010", "SEC-011", "SEC-014",
				"SEC-052", "SEC-053", "SEC-058", "SEC-079", "SEC-080",
			},
			Enumerable: true,
		},
		Practices: providers.RuleSet{
			Declared:   []string{"PRAC-003", "PRAC-009", "PRAC-010", "PRAC-011", "PRAC-012", "PRAC-013", "PRAC-014"},
			Enumerable: false,
			Limits: []providers.RuleLimit{
				{ID: "PRAC-003", Limit: limitPRAC003},
				{ID: "PRAC-009", Limit: limitPRAC009},
				{ID: "PRAC-010", Limit: limitPRAC010},
				{ID: "PRAC-011", Limit: limitPRAC011},
				{ID: "PRAC-012", Limit: limitPRAC012},
				{ID: "PRAC-013", Limit: limitPRAC013},
				{ID: "PRAC-014", Limit: limitPRAC014},
			},
		},
		Surface: []surface.Category{
			surface.CategoryIDOR, surface.CategoryAuthz,
			surface.CategoryOverfetch, surface.CategoryNPlus1,
		},
		CoverageManifest: true,
	}
}
