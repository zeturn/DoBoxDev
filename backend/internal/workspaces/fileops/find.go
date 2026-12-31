package fileops

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

type Match struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type SearchResult struct {
	Matches   []Match `json:"matches"`
	Truncated bool    `json:"truncated"`
}

type NamesResult struct {
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated"`
}

func FindText(root *os.Root, query, start string) (SearchResult, error) {
	result := SearchResult{Matches: []Match{}}
	if !ValidPath(start) || query == "" || len(query) > 4096 || !utf8.ValidString(query) {
		return result, userError("Enter a search string and a path inside the workspace.")
	}
	query = strings.ToLower(query)
	err := workspaceFiles(root, start, func(name string) error {
		if !ValidPath(name) {
			return nil
		}
		dir, err := openDirectory(root, path.Dir(name), false)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer dir.Close()
		file, err := openRegular(dir, path.Base(name))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(file, scanSize+1))
		if err != nil {
			return err
		}
		if len(data) > scanSize || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		lineNumber := 0
		for line := range strings.SplitSeq(string(data), "\n") {
			lineNumber++
			if !strings.Contains(strings.ToLower(line), query) {
				continue
			}
			if len(result.Matches) == 500 {
				result.Truncated = true
				return fs.SkipAll
			}
			line = strings.TrimSuffix(line, "\r")
			characters := 0
			for offset := range line {
				if characters == 300 {
					line = line[:offset]
					break
				}
				characters++
			}
			result.Matches = append(result.Matches, Match{Path: name, Line: lineNumber, Text: line})
		}
		return nil
	})
	if err != nil {
		return result, userError(resultError(err).Error)
	}
	return result, nil
}

func FindNames(root *os.Root, query string) (NamesResult, error) {
	const limit = 200
	result := NamesResult{Paths: []string{}}
	if len(query) > 4096 || !utf8.ValidString(query) {
		return result, userError("Enter a valid filename search.")
	}
	queryRunes := []rune(strings.ToLower(query))
	var pathHits []string
	err := walkWorkspaceFiles(root, ".", -1, func(name string) error {
		if !ValidPath(name) {
			return nil
		}
		if subsequence(strings.ToLower(path.Base(name)), queryRunes) {
			if len(result.Paths) == limit {
				result.Truncated = true
				return fs.SkipAll
			}
			result.Paths = append(result.Paths, name)
		} else if subsequence(strings.ToLower(name), queryRunes) {
			if len(pathHits) == limit {
				result.Truncated = true
			} else {
				pathHits = append(pathHits, name)
			}
		}
		return nil
	})
	n := min(len(pathHits), limit-len(result.Paths))
	result.Truncated = result.Truncated || len(pathHits) > n
	result.Paths = append(result.Paths, pathHits[:n]...)
	if err != nil {
		return result, userError(resultError(err).Error)
	}
	return result, nil
}

func subsequence(value string, query []rune) bool {
	for _, c := range value {
		if len(query) == 0 {
			break
		}
		if c == query[0] {
			query = query[1:]
		}
	}
	return len(query) == 0
}
