package tools

import "github.com/lazzerex/lazzerex-harness-agent/internal/llm"

func IsMutatingTool(name string) bool {
	switch name {
	case "write_file", "edit_file", "run_command":
		return true
	default:
		return false
	}
}

func ReadOnlyDefinitions() []llm.ToolDef {
	all := Definitions()
	filtered := make([]llm.ToolDef, 0, len(all))
	for _, decl := range all {
		if !IsMutatingTool(decl.Name) {
			filtered = append(filtered, decl)
		}
	}
	return filtered
}

func Definitions() []llm.ToolDef {
	return []llm.ToolDef{
		{
			Name:        "list_dir",
			Description: "List files and subdirectories one level deep inside the working directory. Directories end with '/'.",
			Parameters: map[string]llm.ParamDef{
				"path": {
					Type:        llm.ParamString,
					Description: "Relative directory path inside the working directory. Defaults to '.'.",
				},
			},
		},
		{
			Name:        "read_file",
			Description: "Read a text file inside the working directory with line numbers (up to 400 lines or 100 KB per call). Optionally pass start_line and end_line (1-indexed, inclusive) to read a slice. Rejects binary files.",
			Parameters: map[string]llm.ParamDef{
				"path": {
					Type:        llm.ParamString,
					Description: "Relative file path inside the working directory.",
				},
				"start_line": {
					Type:        llm.ParamInteger,
					Description: "Optional 1-indexed start line (inclusive).",
				},
				"end_line": {
					Type:        llm.ParamInteger,
					Description: "Optional 1-indexed end line (inclusive).",
				},
			},
			Required: []string{"path"},
		},
		{
			Name:        "glob_files",
			Description: "Find files matching a glob pattern (supports *, ?, and **) inside the working directory. Skips symlinks, .git, and .env files.",
			Parameters: map[string]llm.ParamDef{
				"pattern": {
					Type:        llm.ParamString,
					Description: "Glob pattern such as '*.go', 'src/**/*.py', or 'test_*.py'.",
				},
				"path": {
					Type:        llm.ParamString,
					Description: "Optional relative subdirectory to search inside. Defaults to '.'.",
				},
			},
			Required: []string{"pattern"},
		},
		{
			Name:        "search_files",
			Description: "Search text files recursively inside the working directory using a case-insensitive substring query. Skips binary files and symlinks.",
			Parameters: map[string]llm.ParamDef{
				"query": {
					Type:        llm.ParamString,
					Description: "Substring to search for.",
				},
				"path": {
					Type:        llm.ParamString,
					Description: "Optional relative file or directory path inside the working directory. Defaults to '.'.",
				},
			},
			Required: []string{"query"},
		},
		{
			Name:        "read_output",
			Description: "Read a line-numbered slice from a previously shunted large tool output by its ID (for example 'out-1').",
			Parameters: map[string]llm.ParamDef{
				"id": {
					Type:        llm.ParamString,
					Description: "Stored output identifier such as 'out-1'.",
				},
				"start_line": {
					Type:        llm.ParamInteger,
					Description: "Optional 1-indexed start line (inclusive).",
				},
				"end_line": {
					Type:        llm.ParamInteger,
					Description: "Optional 1-indexed end line (inclusive).",
				},
			},
			Required: []string{"id"},
		},
		{
			Name:        "write_file",
			Description: "Create or overwrite an entire file inside the working directory, creating parent directories if missing. Prefer edit_file for small changes to existing files. Requires user approval.",
			Parameters: map[string]llm.ParamDef{
				"path": {
					Type:        llm.ParamString,
					Description: "Relative file path inside the working directory.",
				},
				"content": {
					Type:        llm.ParamString,
					Description: "Full text content to write to the file.",
				},
			},
			Required: []string{"path", "content"},
		},
		{
			Name:        "edit_file",
			Description: "Replace one exact text match inside an existing file in the working directory. old_text must match exactly once. Requires user approval.",
			Parameters: map[string]llm.ParamDef{
				"path": {
					Type:        llm.ParamString,
					Description: "Relative file path inside the working directory.",
				},
				"old_text": {
					Type:        llm.ParamString,
					Description: "Exact existing text to replace (must appear exactly once in the file).",
				},
				"new_text": {
					Type:        llm.ParamString,
					Description: "Replacement text.",
				},
			},
			Required: []string{"path", "old_text", "new_text"},
		},
		{
			Name:        "run_command",
			Description: "Run a shell command inside the working directory via sh -c with a 30-second timeout. Requires user approval.",
			Parameters: map[string]llm.ParamDef{
				"command": {
					Type:        llm.ParamString,
					Description: "Shell command text to execute.",
				},
			},
			Required: []string{"command"},
		},
	}
}
