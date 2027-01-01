package mcpserver

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// addPrompts puts ready-made questions in Claude's menu.
func addPrompts(s *mcp.Server) {
	ask := func(what, text string) *mcp.GetPromptResult {
		return &mcp.GetPromptResult{Description: what, Messages: []*mcp.PromptMessage{
			{Role: "user", Content: &mcp.TextContent{Text: text}}}}
	}
	const year = "How my comic year was"
	s.AddPrompt(&mcp.Prompt{
		Name: "my-comic-year", Title: year,
		Description: "Comics finished, pages, your busiest day and what you read most.",
		Arguments:   []*mcp.PromptArgument{{Name: "year", Title: "Year", Description: "Such as 2026. Left empty, it's this year."}},
	}, func(_ context.Context, r *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		when := "this year"
		if y := strings.TrimSpace(r.Params.Arguments["year"]); y != "" {
			when = y
		}
		return ask(year, "How was my comic year? Use LCS's reading_year for "+when+". Tell me the numbers in a few short "+
			"sentences: comics finished, pages, time, my busiest day, and the series and writers I read most. "+
			"Then say one thing about the year that stands out."), nil
	})
}
