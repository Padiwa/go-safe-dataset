package jsonlsplit

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/xolo/go-safe-dataset/internal/identify"
)

type Record struct {
	Values map[string]json.RawMessage
	Order  []string
}

type Source struct {
	FieldName string
	Header    []string
	Records   <-chan Record
	Errors    <-chan error
}

type Options struct {
	Path        string
	TextField   string
	SampleLimit int
}

func Stream(ctx context.Context, opts Options) (*Source, error) {
	f, err := os.Open(opts.Path)
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)

	limit := opts.SampleLimit
	if limit <= 0 {
		limit = 5000
	}

	type kv struct {
		key string
		val string
	}

	headerSet := map[string]struct{}{}
	headers := []string{}
	unionOrder := []string{}
	seen := map[string]int{}

	samples := map[string][]string{}
	rowCount := 0
	sampleBuf := make([]map[string]json.RawMessage, 0, limit)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		raw := append([]byte(nil), line...)
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			f.Close()
			return nil, fmt.Errorf("line %d: invalid JSON: %w", rowCount+1, err)
		}
		rowCount++
		if rowCount <= limit {
			sampleBuf = append(sampleBuf, obj)
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if _, ok := headerSet[k]; !ok {
				headerSet[k] = struct{}{}
				headers = append(headers, k)
				unionOrder = append(unionOrder, k)
				seen[k] = 0
			}
		}
		for k, v := range obj {
			s := string(v)
			if strings.HasPrefix(s, "\"") && strings.HasSuffix(s, "\"") {
				var sv string
				if json.Unmarshal(v, &sv) == nil {
					s = sv
				}
			}
			if len(samples[k]) < limit {
				samples[k] = append(samples[k], s)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}

	if len(headers) == 0 {
		f.Close()
		return nil, fmt.Errorf("no JSON object found in %s", opts.Path)
	}

	fs := make([]identify.FieldSample, len(headers))
	for i, h := range headers {
		fs[i] = identify.FieldSample{
			Name:   h,
			Index:  i,
			Values: samples[h],
		}
	}

	fieldName, err := identify.ChooseField(fs, opts.TextField)
	if err != nil {
		f.Close()
		return nil, err
	}

	recCh := make(chan Record, 64)
	errCh := make(chan error, 1)

	go func() {
		defer f.Close()
		defer close(recCh)
		defer close(errCh)
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 16*1024*1024)
		line := 0
		for sc.Scan() {
			line++
			b := sc.Bytes()
			if len(strings.TrimSpace(string(b))) == 0 {
				continue
			}
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(b, &obj); err != nil {
				errCh <- fmt.Errorf("line %d: invalid JSON: %w", line, err)
				return
			}
			keys := make([]string, 0, len(obj))
			for k := range obj {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			cp := make(map[string]json.RawMessage, len(obj))
			for k, v := range obj {
				cp[k] = v
			}
			select {
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			case recCh <- Record{Values: cp, Order: keys}:
			}
		}
		if err := sc.Err(); err != nil {
			errCh <- err
			return
		}
	}()

	return &Source{
		FieldName: fieldName,
		Header:    headers,
		Records:   recCh,
		Errors:    errCh,
	}, nil
}
