package walk

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"

	"github.com/23jdd/walk/executor"
)

// Person is kept as a small example of the scan tag convention.
type Person struct {
	Name string `wk:"name"`
}

// QueryFrom executes a Cypher query and scans its rows into *[]T, where T is a
// struct (or *struct). Fields are matched to result columns by the `wk` tag,
// falling back to `db`, `json`, and finally the field name. A NULL result is
// written as the zero value for non-pointer fields and as nil for pointer
// fields.
//
// QueryFrom appends to the destination slice, matching database/sql scan
// conventions. The destination must be a non-nil pointer to a slice.
func (db *DB) QueryFrom(val any, ctx context.Context, cypher string, opts QueryOptions) error {
	dest, err := destinationSlice(val)
	if err != nil {
		return err
	}
	result, err := db.Query(ctx, cypher, opts)
	if err != nil {
		return err
	}
	return scanResult(dest, result)
}

// verify reports whether val is a valid QueryFrom destination.
func verify(val any) bool {
	_, err := destinationSlice(val)
	return err == nil
}

var (
	valueType    = reflect.TypeOf(executor.Value{})
	valuePtrType = reflect.TypeOf((*executor.Value)(nil))
	nodeType     = reflect.TypeOf(executor.NodeSummary{})
	edgeType     = reflect.TypeOf(executor.EdgeSummary{})
	pathType     = reflect.TypeOf(executor.PathSummary{})
)

func destinationSlice(val any) (reflect.Value, error) {
	if val == nil {
		return reflect.Value{}, fmt.Errorf("QueryFrom: destination is nil; pass &[]T")
	}
	rv := reflect.ValueOf(val)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return reflect.Value{}, fmt.Errorf("QueryFrom: destination must be a non-nil pointer to a slice, got %T", val)
	}
	sv := rv.Elem()
	if sv.Kind() != reflect.Slice {
		return reflect.Value{}, fmt.Errorf("QueryFrom: destination must point to a slice, got %s", sv.Type())
	}
	elem := sv.Type().Elem()
	if elem.Kind() == reflect.Ptr {
		elem = elem.Elem()
	}
	if elem.Kind() != reflect.Struct {
		return reflect.Value{}, fmt.Errorf("QueryFrom: slice element must be a struct or *struct, got %s", sv.Type().Elem())
	}
	return sv, nil
}

type scanField struct {
	index []int
	name  string
	typ   reflect.Type
	isPtr bool
}

func scanFields(t reflect.Type) []scanField {
	var out []scanField
	collectScanFields(t, nil, &out)
	return out
}

func collectScanFields(t reflect.Type, prefix []int, out *[]scanField) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" { // unexported
			continue
		}
		index := append(append([]int(nil), prefix...), i)
		tag := f.Tag.Get("wk")
		if tag == "" {
			tag = f.Tag.Get("db")
		}
		if tag == "" {
			tag = f.Tag.Get("json")
		}
		name := strings.Split(tag, ",")[0]
		if name == "-" {
			continue
		}
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct {
			collectScanFields(f.Type, index, out)
			continue
		}
		if name == "" {
			name = f.Name
		}
		typ := f.Type
		isPtr := typ.Kind() == reflect.Ptr
		if isPtr {
			typ = typ.Elem()
		}
		*out = append(*out, scanField{index: index, name: name, typ: typ, isPtr: isPtr})
	}
}

func scanResult(dest reflect.Value, result *Result) error {
	if result == nil || len(result.Rows) == 0 {
		return nil
	}
	elemType := dest.Type().Elem()
	structType := elemType
	if structType.Kind() == reflect.Ptr {
		structType = structType.Elem()
	}
	fields := scanFields(structType)
	if len(fields) == 0 {
		return fmt.Errorf("QueryFrom: %s has no scannable fields", structType)
	}

	// Resolve each result column to one struct field. Exact tag wins, then a
	// case-insensitive match, then the last path element (n.name -> name).
	colIndex := make([]int, len(result.Columns))
	for i := range colIndex {
		colIndex[i] = -1
	}
	used := make(map[int]bool)
	for ci, col := range result.Columns {
		candidates := []string{col, strings.ToLower(col)}
		if dot := strings.LastIndexByte(col, '.'); dot >= 0 && dot+1 < len(col) {
			last := col[dot+1:]
			candidates = append(candidates, last, strings.ToLower(last))
		}
		for _, name := range candidates {
			for fi := range fields {
				if used[fi] {
					continue
				}
				if fields[fi].name == name || strings.EqualFold(fields[fi].name, name) {
					colIndex[ci] = fi
					used[fi] = true
					break
				}
			}
			if colIndex[ci] >= 0 {
				break
			}
		}
	}

	for rowNum, row := range result.Rows {
		if len(row) == 0 {
			continue
		}
		var elem reflect.Value
		var target reflect.Value
		if elemType.Kind() == reflect.Ptr {
			elem = reflect.New(elemType.Elem())
			target = elem.Elem()
		} else {
			elem = reflect.New(elemType).Elem()
			target = elem
		}
		for ci, cell := range row {
			fi := -1
			if ci < len(colIndex) {
				fi = colIndex[ci]
			}
			if fi < 0 {
				continue
			}
			field := target.FieldByIndex(fields[fi].index)
			if err := assignScanValue(field, cell); err != nil {
				col := ""
				if ci < len(result.Columns) {
					col = result.Columns[ci]
				}
				return fmt.Errorf("QueryFrom: row %d column %q: %w", rowNum, col, err)
			}
		}
		dest.Set(reflect.Append(dest, elem))
	}
	return nil
}

func assignScanValue(field reflect.Value, src any) error {
	// NULL: leave non-pointer fields at their zero value; pointer fields stay nil.
	if src == nil {
		if field.Kind() == reflect.Ptr {
			field.SetZero()
		}
		return nil
	}

	// Keep executor.Value fields intact (including their tagged type).
	if field.Type() == valueType {
		if v, ok := src.(executor.Value); ok {
			field.Set(reflect.ValueOf(v))
			return nil
		}
		return fmt.Errorf("cannot assign %T to executor.Value", src)
	}
	if field.Type() == valuePtrType {
		v, ok := src.(executor.Value)
		if !ok {
			return fmt.Errorf("cannot assign %T to *executor.Value", src)
		}
		p := reflect.New(valueType)
		p.Elem().Set(reflect.ValueOf(v))
		field.Set(p)
		return nil
	}

	// Unwrap the database scalar representation.
	if v, ok := src.(executor.Value); ok {
		if v.IsNull() {
			if field.Kind() == reflect.Ptr {
				field.SetZero()
			}
			return nil
		}
		src = v.Any()
	}

	switch field.Kind() {
	case reflect.Ptr:
		// Allocate only for non-NULL values; NULL already returned above.
		elem := reflect.New(field.Type().Elem())
		if err := assignScanValue(elem.Elem(), src); err != nil {
			return err
		}
		field.Set(elem)
		return nil
	case reflect.Interface:
		if field.NumMethod() == 0 {
			field.Set(reflect.ValueOf(src))
			return nil
		}
		v := reflect.ValueOf(src)
		if v.IsValid() && v.Type().AssignableTo(field.Type()) {
			field.Set(v)
			return nil
		}
		return fmt.Errorf("cannot assign %T to %s", src, field.Type())
	case reflect.String:
		switch x := src.(type) {
		case string:
			field.SetString(x)
			return nil
		case []byte:
			field.SetString(string(x))
			return nil
		default:
			return fmt.Errorf("cannot assign %T to %s", src, field.Type())
		}
	case reflect.Bool:
		if x, ok := src.(bool); ok {
			field.SetBool(x)
			return nil
		}
		return fmt.Errorf("cannot assign %T to %s", src, field.Type())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := scanInt(src)
		if err != nil {
			return err
		}
		if field.OverflowInt(n) {
			return fmt.Errorf("%d overflows %s", n, field.Type())
		}
		field.SetInt(n)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n, err := scanInt(src)
		if err != nil {
			return err
		}
		if n < 0 {
			return fmt.Errorf("%d cannot be assigned to %s", n, field.Type())
		}
		if field.OverflowUint(uint64(n)) {
			return fmt.Errorf("%d overflows %s", n, field.Type())
		}
		field.SetUint(uint64(n))
		return nil
	case reflect.Float32, reflect.Float64:
		f, err := scanFloat(src)
		if err != nil {
			return err
		}
		if field.OverflowFloat(f) {
			return fmt.Errorf("%v overflows %s", f, field.Type())
		}
		field.SetFloat(f)
		return nil
	case reflect.Slice:
		if field.Type().Elem().Kind() == reflect.Uint8 {
			switch x := src.(type) {
			case []byte:
				field.SetBytes(append([]byte(nil), x...))
				return nil
			case string:
				field.SetBytes([]byte(x))
				return nil
			}
		}
	}

	// Exact or convertible struct values (NodeSummary, EdgeSummary, ...).
	v := reflect.ValueOf(src)
	if v.IsValid() {
		if v.Type().AssignableTo(field.Type()) {
			field.Set(v)
			return nil
		}
		if v.Type().ConvertibleTo(field.Type()) &&
			(field.Type() == nodeType || field.Type() == edgeType || field.Type() == pathType) {
			field.Set(v.Convert(field.Type()))
			return nil
		}
	}
	return fmt.Errorf("cannot assign %T to %s", src, field.Type())
}

func scanInt(src any) (int64, error) {
	switch x := src.(type) {
	case int:
		return int64(x), nil
	case int8:
		return int64(x), nil
	case int16:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case int64:
		return x, nil
	case uint:
		if uint64(x) > math.MaxInt64 {
			return 0, fmt.Errorf("%d overflows integer field", x)
		}
		return int64(x), nil
	case uint8:
		return int64(x), nil
	case uint16:
		return int64(x), nil
	case uint32:
		return int64(x), nil
	case uint64:
		if x > math.MaxInt64 {
			return 0, fmt.Errorf("%d overflows integer field", x)
		}
		return int64(x), nil
	case float32:
		return int64(x), nil
	case float64:
		return int64(x), nil
	default:
		return 0, fmt.Errorf("cannot assign %T to integer field", src)
	}
}

func scanFloat(src any) (float64, error) {
	switch x := src.(type) {
	case float32:
		return float64(x), nil
	case float64:
		return x, nil
	case int:
		return float64(x), nil
	case int8:
		return float64(x), nil
	case int16:
		return float64(x), nil
	case int32:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case uint:
		return float64(x), nil
	case uint8:
		return float64(x), nil
	case uint16:
		return float64(x), nil
	case uint32:
		return float64(x), nil
	case uint64:
		return float64(x), nil
	default:
		return 0, fmt.Errorf("cannot assign %T to float field", src)
	}
}
