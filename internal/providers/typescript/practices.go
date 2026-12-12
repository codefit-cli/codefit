package typescript

import (
	"github.com/codefit-cli/codefit/internal/core/findings"
	"github.com/codefit-cli/codefit/internal/providers"
)

// AnalyzePractices runs the TypeScript practices checks over src and returns
// their findings. It parses on its own; AnalyzePracticesFile returns exactly
// these findings, in this order, together with the parse status of the tree
// they came from (TestAnalyzePractices_EqualsAnalyzePracticesFile pins it).
func (p *Provider) AnalyzePractices(src providers.SourceFile) ([]findings.Finding, error) {
	root, err := p.Parse(src)
	if err != nil {
		return nil, err
	}
	return practiceFindings(root.(tsNode), src.Path), nil
}

// AnalyzePracticesFile parses src ONCE and returns, from that one tree, the
// practices findings and its parse status (providers.PracticesFileAnalyzer,
// R7 point 6). The parser recovers from errors, so damage is reported through
// the status; an error means the parser itself could not run.
func (*Provider) AnalyzePracticesFile(src providers.SourceFile) (providers.PracticesAnalysis, error) {
	tree, root, err := parseTree(src)
	if err != nil {
		return providers.PracticesAnalysis{}, err
	}
	return providers.PracticesAnalysis{
		Findings: practiceFindings(root, src.Path),
		Parse:    parseStatusOf(tree),
	}, nil
}

// practiceFindings runs every practices check over one parsed file. The check
// table arrives with the rules; until then there is nothing to run.
func practiceFindings(tsNode, string) []findings.Finding {
	return nil
}
