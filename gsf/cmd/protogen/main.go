// protogen — gsf 框架自带的协议代码生成工具。
// 根据 proto 文件自动生成：
//   1. 消息结构体（Go struct）
//   2. 消息类型常量
//   3. Handler 接口（每个 proto 文件一个接口）
//   4. 自动注册代码
//   5. (可选) 前端 TypeScript 接口
//
// 解析器基于 tokenizer + 作用域感知,支持:行/块注释、嵌套 message/enum
// (扁平化为 Outer_Inner)、oneof(成员摊平进父消息)、map<K,V>、repeated、
// option(type_start / go_import)。注释与字符串字面量内的 { } 不会误判作用域。
//
// 生成的代码依赖 gsf 框架。在本仓库外使用时,用 -gsf-import 指定 gsf 在你的
// module 下的导入路径(默认 server-base/gsf);生成代码始终以 gsf 这个名字引用它,
// 路径末段非 gsf 时会自动加别名,因此任意 module 路径都能编过。
//
// 用法(在 gsf 模块根目录执行):
//   # 单文件
//   go run ./cmd/protogen -input=path/to/game.proto -outdir=path/to/gen -package=gen
//
//   # 整个目录（所有 .proto 文件）
//   go run ./cmd/protogen -input=path/to/proto/ -outdir=path/to/gen -package=gen
//
//   # 多文件（逗号分隔）+ 指定下游 gsf 导入路径
//   go run ./cmd/protogen -input=a.proto,b.proto -outdir=gen -gsf-import=github.com/acme/server/gsf

package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

var (
	inputPath = flag.String("input", "", "proto file, comma-separated files, or directory")
	outDir    = flag.String("outdir", "gen", "output directory")
	pkgName   = flag.String("package", "gen", "package name for generated code")
	startType = flag.Int("start", 10, "starting message type number (0-9 reserved)")
	tsOutDir  = flag.String("ts-out", "", "if set, also emit TypeScript interfaces (.ts) to this dir")
	gsfImport = flag.String("gsf-import", "server-base/gsf", "import path of the gsf framework in generated code (set to your module path when used outside this repo)")
)

// gsfImportLine 生成对 gsf 框架的 import 行。生成代码统一以 gsf 这个名字引用框架,
// 因此当导入路径末段不是 gsf 时(下游自定义 module 路径)自动加别名,保证可编译;
// 末段为 gsf 时不加别名,避免冗余别名的 lint 告警。
func gsfImportLine(path string) string {
	base := path[strings.LastIndex(path, "/")+1:]
	if base == "gsf" {
		return fmt.Sprintf("import %q\n\n", path)
	}
	return fmt.Sprintf("import gsf %q\n\n", path)
}

// ============================================================
// 数据模型
// ============================================================

type protoField struct {
	Name       string
	Tag        int
	RawType    string // proto 原始类型(标量名 / 消息名 / 限定名;map 时为空)
	IsRepeated bool
	IsMap      bool
	MapKeyRaw  string
	MapValRaw  string

	// 解析后(由 resolveField 填充)
	GoType  string // 最终 Go 类型(含 []/map/*)
	TSType  string // 最终 TS 类型(含 []/Record)
	JSONTag string // json tag 值(Name 或 Name,string)
}

type protoMsg struct {
	Name    string   // 扁平化全名(嵌套 → Outer_Inner)
	Path    []string // 作用域路径(含自身,用于类型解析)
	Fields  []protoField
	MsgType int
}

type protoEnum struct {
	Name   string
	Values []enumValue
}

type enumValue struct {
	Name  string
	Value int
}

type protoFile struct {
	FileName  string
	Messages  []protoMsg
	Enums     []protoEnum
	GoImports []string // go_import option declared in the file
	TypeStart int      // option type_start (服务消息起始 ID)
	TypeRange int      // option type_range (预留 ID 数量,用于生成路由范围)
}

// ============================================================
// main
// ============================================================

func main() {
	flag.Parse()

	if *inputPath == "" {
		fmt.Println("Usage: protogen -input=<proto_file|dir|file1,file2> [-outdir=gen] [-package=gen] [-start=10] [-gsf-import=server-base/gsf]")
		os.Exit(1)
	}

	protoFiles := resolveInputFiles(*inputPath)
	if len(protoFiles) == 0 {
		fmt.Println("No .proto files found")
		os.Exit(1)
	}

	// 全局类型计数器(跨文件递增,确保不冲突)
	typeCounter := *startType

	var files []protoFile
	for _, path := range protoFiles {
		files = append(files, parseProtoFile(path, &typeCounter))
	}

	// 构建全局符号表(跨文件,同 Go 包内可无限定名互相引用)
	symbols := map[string]bool{}
	enums := map[string]bool{}
	for _, f := range files {
		for _, m := range f.Messages {
			symbols[m.Name] = true
		}
		for _, e := range f.Enums {
			enums[e.Name] = true
		}
	}

	// 解析每个字段的最终 Go / TS 类型
	for fi := range files {
		for mi := range files[fi].Messages {
			m := &files[fi].Messages[mi]
			for k := range m.Fields {
				resolveField(&m.Fields[k], m.Path, symbols, enums)
			}
		}
	}

	os.MkdirAll(*outDir, 0o755)

	var tsFiles []string
	for _, f := range files {
		if len(f.Messages) == 0 {
			continue
		}

		msgsCode := generateMessages(f)
		msgsPath := filepath.Join(*outDir, fmt.Sprintf("messages_%s.go", f.FileName))
		os.WriteFile(msgsPath, []byte(msgsCode), 0o644)
		fmt.Printf("Generated: %s (%d structs)\n", msgsPath, len(f.Messages))

		handlersCode := generateHandlers(f)
		handlersPath := filepath.Join(*outDir, fmt.Sprintf("handlers_%s.go", f.FileName))
		os.WriteFile(handlersPath, []byte(handlersCode), 0o644)
		fmt.Printf("Generated: %s\n", handlersPath)

		if *tsOutDir != "" {
			os.MkdirAll(*tsOutDir, 0o755)
			tsCode := generateTS(f)
			tsPath := filepath.Join(*tsOutDir, fmt.Sprintf("%s.ts", f.FileName))
			os.WriteFile(tsPath, []byte(tsCode), 0o644)
			fmt.Printf("Generated: %s\n", tsPath)
			tsFiles = append(tsFiles, f.FileName)
		}
	}

	// TS barrel:index.ts 统一 re-export,前端一处 import
	if *tsOutDir != "" && len(tsFiles) > 0 {
		var sb strings.Builder
		sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n\n")
		for _, name := range tsFiles {
			fmt.Fprintf(&sb, "export * from \"./%s\";\n", name)
		}
		indexPath := filepath.Join(*tsOutDir, "index.ts")
		os.WriteFile(indexPath, []byte(sb.String()), 0o644)
		fmt.Printf("Generated: %s\n", indexPath)
	}

	registerCode := generateRegisterAll(files)
	registerPath := filepath.Join(*outDir, "register.go")
	os.WriteFile(registerPath, []byte(registerCode), 0o644)
	fmt.Printf("Generated: %s\n", registerPath)

	total := 0
	for _, f := range files {
		total += len(f.Messages)
	}
	fmt.Printf("\nDone: %d files, %d messages total\n", len(files), total)
}

// resolveInputFiles 解析输入路径(目录 / 逗号分隔 / 单文件)
func resolveInputFiles(input string) []string {
	info, err := os.Stat(input)
	if err == nil && info.IsDir() {
		var files []string
		filepath.Walk(input, func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && strings.HasSuffix(path, ".proto") {
				files = append(files, path)
			}
			return nil
		})
		return files
	}

	parts := strings.Split(input, ",")
	var files []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			files = append(files, p)
		}
	}
	return files
}

// ============================================================
// 词法 / 语法解析
// ============================================================

type tokKind int

const (
	tEOF tokKind = iota
	tIdent
	tNumber
	tString
	tPunct
)

type token struct {
	kind tokKind
	s    string
}

// stripComments 去掉行注释(//)与块注释(/* */),但保留字符串字面量内的内容,
// 这样注释或字符串里出现的 { } 不会被作用域解析误判。
func stripComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"':
			b.WriteByte(c)
			i++
			for i < len(s) {
				if s[i] == '\\' && i+1 < len(s) {
					b.WriteByte(s[i])
					b.WriteByte(s[i+1])
					i += 2
					continue
				}
				b.WriteByte(s[i])
				if s[i] == '"' {
					i++
					break
				}
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '/':
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			i += 2
			b.WriteByte(' ') // 防止 token 粘连
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

func tokenize(s string) []token {
	identStart := func(c byte) bool {
		return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	identPart := func(c byte) bool {
		return c == '_' || c == '.' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
	}

	var toks []token
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '"':
			i++
			var sb strings.Builder
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' && i+1 < len(s) {
					sb.WriteByte(s[i+1])
					i += 2
					continue
				}
				sb.WriteByte(s[i])
				i++
			}
			i++ // 收尾引号
			toks = append(toks, token{tString, sb.String()})
		case c >= '0' && c <= '9':
			start := i
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				i++
			}
			toks = append(toks, token{tNumber, s[start:i]})
		case identStart(c):
			start := i
			for i < len(s) && identPart(s[i]) {
				i++
			}
			toks = append(toks, token{tIdent, s[start:i]})
		default:
			toks = append(toks, token{tPunct, string(c)})
			i++
		}
	}
	return toks
}

type parser struct {
	toks        []token
	pos         int
	typeCounter *int
	msgs        []protoMsg
	enums       []protoEnum
	goImports   []string
	typeStart   int // file-level type_start value
	typeRange   int // file-level type_range value
}

func (p *parser) cur() token {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return token{tEOF, ""}
}

func (p *parser) eat() token {
	t := p.cur()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *parser) isPunct(s string) bool {
	c := p.cur()
	return c.kind == tPunct && c.s == s
}

// expect 当前是指定标点则消费;否则不前进(对合法 proto 输入恒成立)。
func (p *parser) expect(s string) {
	if p.isPunct(s) {
		p.eat()
	}
}

// skipToSemi 跳到(并消费)分号,跨过其间的平衡花括号。
func (p *parser) skipToSemi() {
	depth := 0
	for {
		t := p.eat()
		if t.kind == tEOF {
			return
		}
		if t.kind == tPunct {
			switch t.s {
			case "{":
				depth++
			case "}":
				if depth > 0 {
					depth--
				}
			case ";":
				if depth == 0 {
					return
				}
			}
		}
	}
}

// skipBlock 跳过一对平衡花括号(假设当前即 "{")。
func (p *parser) skipBlock() {
	if !p.isPunct("{") {
		return
	}
	depth := 0
	for {
		t := p.eat()
		if t.kind == tEOF {
			return
		}
		if t.kind == tPunct {
			if t.s == "{" {
				depth++
			}
			if t.s == "}" {
				depth--
				if depth == 0 {
					return
				}
			}
		}
	}
}

// number 读取整数(支持前导负号,用于 enum 负值)。
func (p *parser) number() int {
	neg := false
	if p.isPunct("-") {
		neg = true
		p.eat()
	}
	t := p.eat()
	v, _ := strconv.Atoi(t.s)
	if neg {
		v = -v
	}
	return v
}

func (p *parser) parseTop() {
	for {
		t := p.cur()
		if t.kind == tEOF {
			return
		}
		if t.kind == tIdent {
			switch t.s {
			case "syntax", "package", "import":
				p.eat()
				p.skipToSemi()
			case "option":
				p.eat()
				p.parseOption()
			case "message":
				p.eat()
				p.parseMessage(nil)
			case "enum":
				p.eat()
				p.parseEnum(nil)
			default:
				p.eat()
				if p.isPunct("{") {
					p.skipBlock()
				} else {
					p.skipToSemi()
				}
			}
		} else {
			p.eat()
		}
	}
}

func (p *parser) parseOption() {
	if p.cur().kind != tIdent {
		p.skipToSemi()
		return
	}
	name := p.eat().s
	p.expect("=")
	val := p.eat()
	p.skipToSemi()

	switch name {
	case "type_start":
		if val.kind == tNumber {
			if v, err := strconv.Atoi(val.s); err == nil && v > 0 {
				*p.typeCounter = v
				p.typeStart = v
			}
		}
	case "type_range":
		if val.kind == tNumber {
			if v, err := strconv.Atoi(val.s); err == nil && v > 0 {
				p.typeRange = v
			}
		}
	case "go_import":
		if val.kind == tString && val.s != "" {
			p.goImports = append(p.goImports, val.s)
		}
	}
}

func (p *parser) parseMessage(scope []string) {
	if p.cur().kind != tIdent {
		return
	}
	name := p.eat().s
	path := append(append([]string{}, scope...), name)
	msg := protoMsg{Name: strings.Join(path, "_"), Path: path}
	p.expect("{")

	for {
		t := p.cur()
		if t.kind == tEOF {
			break
		}
		if p.isPunct("}") {
			p.eat()
			break
		}
		if t.kind == tIdent {
			switch t.s {
			case "message":
				p.eat()
				p.parseMessage(path) // 嵌套消息 → 扁平化
			case "enum":
				p.eat()
				p.parseEnum(path)
			case "oneof":
				p.eat()
				p.parseOneof(&msg)
			case "reserved", "option":
				p.eat()
				p.skipToSemi()
			case "map":
				if f, ok := p.parseMapField(); ok {
					msg.Fields = append(msg.Fields, f)
				}
			case "repeated":
				p.eat()
				if f, ok := p.parseField(true); ok {
					msg.Fields = append(msg.Fields, f)
				}
			case "optional", "required":
				p.eat()
				if f, ok := p.parseField(false); ok {
					msg.Fields = append(msg.Fields, f)
				}
			default:
				if f, ok := p.parseField(false); ok {
					msg.Fields = append(msg.Fields, f)
				}
			}
		} else {
			p.eat()
		}
	}

	msg.MsgType = *p.typeCounter
	*p.typeCounter++
	p.msgs = append(p.msgs, msg)
}

func (p *parser) parseField(repeated bool) (protoField, bool) {
	if p.cur().kind != tIdent {
		p.eat()
		return protoField{}, false
	}
	typ := p.eat().s
	if p.cur().kind != tIdent {
		p.skipToSemi()
		return protoField{}, false
	}
	name := p.eat().s
	p.expect("=")
	tag := p.number()
	p.skipToSemi() // 消费 ; 及可能的字段选项 [...]
	return protoField{Name: name, Tag: tag, RawType: typ, IsRepeated: repeated}, true
}

func (p *parser) parseMapField() (protoField, bool) {
	p.eat() // map
	p.expect("<")
	if p.cur().kind != tIdent {
		p.skipToSemi()
		return protoField{}, false
	}
	key := p.eat().s
	p.expect(",")
	if p.cur().kind != tIdent {
		p.skipToSemi()
		return protoField{}, false
	}
	val := p.eat().s
	p.expect(">")
	if p.cur().kind != tIdent {
		p.skipToSemi()
		return protoField{}, false
	}
	name := p.eat().s
	p.expect("=")
	tag := p.number()
	p.skipToSemi()
	return protoField{Name: name, Tag: tag, IsMap: true, MapKeyRaw: key, MapValRaw: val}, true
}

// parseOneof 把 oneof 成员摊平为父消息的普通(单值)字段。JSON/二进制 wire 下
// 这是常见简化:同一时刻只有一个被赋值,其余为零值。
func (p *parser) parseOneof(msg *protoMsg) {
	if p.cur().kind == tIdent {
		p.eat() // oneof 名(忽略)
	}
	p.expect("{")
	for {
		t := p.cur()
		if t.kind == tEOF {
			return
		}
		if p.isPunct("}") {
			p.eat()
			return
		}
		if t.kind == tIdent {
			if t.s == "option" {
				p.eat()
				p.skipToSemi()
				continue
			}
			if f, ok := p.parseField(false); ok {
				msg.Fields = append(msg.Fields, f)
			}
		} else {
			p.eat()
		}
	}
}

func (p *parser) parseEnum(scope []string) {
	if p.cur().kind != tIdent {
		return
	}
	name := p.eat().s
	full := strings.Join(append(append([]string{}, scope...), name), "_")
	p.expect("{")
	e := protoEnum{Name: full}
	for {
		t := p.cur()
		if t.kind == tEOF {
			break
		}
		if p.isPunct("}") {
			p.eat()
			break
		}
		if t.kind == tIdent {
			if t.s == "option" || t.s == "reserved" {
				p.eat()
				p.skipToSemi()
				continue
			}
			vname := p.eat().s
			p.expect("=")
			v := p.number()
			p.skipToSemi()
			e.Values = append(e.Values, enumValue{Name: vname, Value: v})
		} else {
			p.eat()
		}
	}
	p.enums = append(p.enums, e)
}

// parseSource 解析一段 proto 源码(已便于单测)。
func parseSource(src string, typeCounter *int) ([]protoMsg, []protoEnum, []string, int, int) {
	p := &parser{toks: tokenize(stripComments(src)), typeCounter: typeCounter}
	p.parseTop()
	return p.msgs, p.enums, p.goImports, p.typeStart, p.typeRange
}

func parseProtoFile(path string, typeCounter *int) protoFile {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading %s: %v\n", path, err)
		return protoFile{FileName: strings.TrimSuffix(filepath.Base(path), ".proto")}
	}
	msgs, enums, goImports, typeStart, typeRange := parseSource(string(data), typeCounter)
	return protoFile{
		FileName:  strings.TrimSuffix(filepath.Base(path), ".proto"),
		Messages:  msgs,
		Enums:     enums,
		GoImports: goImports,
		TypeStart: typeStart,
		TypeRange: typeRange,
	}
}

// ============================================================
// 类型解析
// ============================================================

func scalarGo(pt string) (string, bool) {
	switch pt {
	case "float":
		return "float32", true
	case "double":
		return "float64", true
	case "int32", "sint32", "sfixed32":
		return "int32", true
	case "int64", "sint64", "sfixed64":
		return "int64", true
	case "uint32", "fixed32":
		return "uint32", true
	case "uint64", "fixed64":
		return "uint64", true
	case "bool":
		return "bool", true
	case "string":
		return "string", true
	case "bytes":
		return "[]byte", true
	}
	return "", false
}

func scalarTS(pt string) (string, bool) {
	switch pt {
	case "float", "double",
		"int32", "sint32", "sfixed32", "uint32", "fixed32",
		"int64", "sint64", "sfixed64", "uint64", "fixed64":
		return "number", true
	case "bool":
		return "boolean", true
	case "string", "bytes": // bytes 经 Go JSON 编码为 base64 字符串
		return "string", true
	}
	return "", false
}

// is64BitInt 判断是否为 64 位整型(proto3 JSON 规范要求编码为字符串,避免 JS 精度丢失)。
func is64BitInt(pt string) bool {
	switch pt {
	case "int64", "uint64", "sint64", "fixed64", "sfixed64":
		return true
	}
	return false
}

// resolveGoSingular 把一个 proto 类型解析为单值 Go 类型。本地消息/enum 用值语义;
// 解析不到但带包前缀(含 .)的视为外部消息,用指针;其余原样返回。
func resolveGoSingular(raw string, path []string, symbols, enums map[string]bool) string {
	if g, ok := scalarGo(raw); ok {
		return g
	}
	norm := strings.ReplaceAll(raw, ".", "_")
	for k := len(path); k >= 0; k-- {
		cand := norm
		if k > 0 {
			cand = strings.Join(path[:k], "_") + "_" + norm
		}
		if symbols[cand] || enums[cand] {
			return cand
		}
	}
	if strings.Contains(raw, ".") {
		return "*" + raw
	}
	return raw
}

func resolveTSSingular(raw string, path []string, symbols, enums map[string]bool) string {
	if t, ok := scalarTS(raw); ok {
		return t
	}
	norm := strings.ReplaceAll(raw, ".", "_")
	for k := len(path); k >= 0; k-- {
		cand := norm
		if k > 0 {
			cand = strings.Join(path[:k], "_") + "_" + norm
		}
		if symbols[cand] || enums[cand] {
			return cand
		}
	}
	if i := strings.LastIndex(raw, "."); i >= 0 {
		return raw[i+1:]
	}
	return raw
}

// resolveField 填充字段的最终 Go / TS 类型与 json tag。
func resolveField(f *protoField, path []string, symbols, enums map[string]bool) {
	if f.IsMap {
		kGo, ok := scalarGo(f.MapKeyRaw)
		if !ok {
			kGo = "string"
		}
		vGo := resolveGoSingular(f.MapValRaw, path, symbols, enums)
		vTS := resolveTSSingular(f.MapValRaw, path, symbols, enums)
		f.GoType = "map[" + kGo + "]" + vGo
		f.TSType = "Record<string, " + vTS + ">"
		f.JSONTag = f.Name
		return
	}

	goBase := resolveGoSingular(f.RawType, path, symbols, enums)
	tsBase := resolveTSSingular(f.RawType, path, symbols, enums)
	if f.IsRepeated {
		f.GoType = "[]" + goBase
		f.TSType = tsBase + "[]"
	} else {
		f.GoType = goBase
		f.TSType = tsBase
	}

	// 64 位整型(非 repeated)按 proto3 JSON 规范编码为字符串,前后端对齐。
	if is64BitInt(f.RawType) && !f.IsRepeated {
		f.JSONTag = f.Name + ",string"
		f.TSType = "string"
	} else {
		f.JSONTag = f.Name
	}
}

// ============================================================
// 代码生成
// ============================================================

func generateMessages(f protoFile) string {
	var sb strings.Builder
	sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n")
	fmt.Fprintf(&sb, "package %s\n\n", *pkgName)

	if len(f.GoImports) > 0 {
		sb.WriteString("import (\n")
		for _, imp := range f.GoImports {
			fmt.Fprintf(&sb, "\t%q\n", imp)
		}
		sb.WriteString(")\n\n")
	}

	for _, e := range f.Enums {
		fmt.Fprintf(&sb, "type %s int32\n\n", e.Name)
		sb.WriteString("const (\n")
		for _, v := range e.Values {
			fmt.Fprintf(&sb, "\t%s_%s %s = %d\n", e.Name, v.Name, e.Name, v.Value)
		}
		sb.WriteString(")\n\n")
	}

	for _, m := range f.Messages {
		fmt.Fprintf(&sb, "type %s struct {\n", m.Name)
		for _, field := range m.Fields {
			// json tag 可能带 ,string(64 位整型);msgpack 二进制原生支持 int64,用原名。
			fmt.Fprintf(&sb, "\t%s %s `json:%q msgpack:%q`\n",
				snakeToPascal(field.Name), field.GoType, field.JSONTag, field.Name)
		}
		sb.WriteString("}\n\n")
	}
	return sb.String()
}

func generateHandlers(f protoFile) string {
	var sb strings.Builder
	sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n")
	fmt.Fprintf(&sb, "package %s\n\n", *pkgName)
	sb.WriteString(gsfImportLine(*gsfImport))

	fmt.Fprintf(&sb, "// %s 消息类型\n", snakeToPascal(f.FileName))
	sb.WriteString("const (\n")
	// 路由范围常量（当 type_range 被指定时生成）
	if f.TypeRange > 0 {
		routePrefix := "Route" + snakeToPascal(f.FileName)
		fmt.Fprintf(&sb, "\t%sMin uint16 = %d\n", routePrefix, f.TypeStart)
		fmt.Fprintf(&sb, "\t%sMax uint16 = %d\n\n", routePrefix, f.TypeStart+f.TypeRange-1)
	}
	for _, m := range f.Messages {
		fmt.Fprintf(&sb, "\tMsgType%s uint16 = %d\n", m.Name, m.MsgType)
	}
	sb.WriteString(")\n\n")

	type pair struct {
		reqName, respName, baseName string
	}
	var pairs []pair
	reqMap := make(map[string]struct{})
	for _, m := range f.Messages {
		if strings.HasSuffix(m.Name, "Req") {
			reqMap[strings.TrimSuffix(m.Name, "Req")] = struct{}{}
		}
	}
	for _, m := range f.Messages {
		if strings.HasSuffix(m.Name, "Resp") {
			base := strings.TrimSuffix(m.Name, "Resp")
			if _, ok := reqMap[base]; ok {
				pairs = append(pairs, pair{base + "Req", base + "Resp", base})
			}
		}
	}

	if len(pairs) == 0 {
		return sb.String()
	}

	interfaceName := snakeToPascal(f.FileName) + "Handler"

	fmt.Fprintf(&sb, "// %s 业务层需要实现的接口\n", interfaceName)
	fmt.Fprintf(&sb, "type %s interface {\n", interfaceName)
	for _, p := range pairs {
		fmt.Fprintf(&sb, "\tHandle%s(s *gsf.Session, req *%s) (*%s, error)\n",
			p.baseName, p.reqName, p.respName)
	}
	sb.WriteString("}\n\n")

	registerFn := "Register" + snakeToPascal(f.FileName) + "Handlers"
	fmt.Fprintf(&sb, "// %s 注册 %s 的所有 handler\n", registerFn, f.FileName)
	fmt.Fprintf(&sb, "func %s(router *gsf.Router, h %s) {\n", registerFn, interfaceName)
	for _, p := range pairs {
		fmt.Fprintf(&sb, "\trouter.Handle(MsgType%s, handle%sReq(h))\n", p.reqName, p.baseName)
	}
	sb.WriteString("}\n\n")

	for _, p := range pairs {
		fmt.Fprintf(&sb, "func handle%sReq(h %s) gsf.HandlerFunc {\n", p.baseName, interfaceName)
		sb.WriteString("\treturn func(s *gsf.Session, msg *gsf.Msg) {\n")
		fmt.Fprintf(&sb, "\t\treq := &%s{}\n", p.reqName)
		sb.WriteString("\t\tif err := s.Codec().Unmarshal(msg.Data, req); err != nil {\n")
		sb.WriteString("\t\t\tgsf.SendError(s, gsf.ErrCodeInvalidMsg, \"unmarshal failed\")\n")
		sb.WriteString("\t\t\treturn\n")
		sb.WriteString("\t\t}\n")
		sb.WriteString("\t\tif err := gsf.ValidateStruct(req); err != nil {\n")
		sb.WriteString("\t\t\tgsf.SendError(s, gsf.ErrCodeBadRequest, err.Error())\n")
		sb.WriteString("\t\t\treturn\n")
		sb.WriteString("\t\t}\n")
		fmt.Fprintf(&sb, "\t\tresp, err := h.Handle%s(s, req)\n", p.baseName)
		sb.WriteString("\t\tif err != nil {\n")
		sb.WriteString("\t\t\tgsf.SendError(s, gsf.ErrCodeInternal, err.Error())\n")
		sb.WriteString("\t\t\treturn\n")
		sb.WriteString("\t\t}\n")
		fmt.Fprintf(&sb, "\t\tif err := s.SendProto(MsgType%s, resp); err != nil {\n", p.respName)
		fmt.Fprintf(&sb, "\t\t\tgsf.Logger.Error(\"send response failed\", \"msg_type\", MsgType%s, \"error\", err)\n", p.respName)
		sb.WriteString("\t\t}\n")
		sb.WriteString("\t}\n")
		sb.WriteString("}\n\n")
	}

	return sb.String()
}

// generateRegisterAll 生成聚合注册文件
func generateRegisterAll(files []protoFile) string {
	var sb strings.Builder
	sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n")
	fmt.Fprintf(&sb, "package %s\n\n", *pkgName)
	sb.WriteString(gsfImportLine(*gsfImport))

	sb.WriteString("// AllHandlers 聚合所有 proto 文件的 handler 接口\n")
	sb.WriteString("// 如果业务层想一个 struct 实现所有接口，可以组合这个\n")
	sb.WriteString("type AllHandlers interface {\n")
	for _, f := range files {
		if len(findPairs(f.Messages)) > 0 {
			fmt.Fprintf(&sb, "\t%sHandler\n", snakeToPascal(f.FileName))
		}
	}
	sb.WriteString("}\n\n")

	sb.WriteString("// RegisterAll 一键注册所有 handler\n")
	sb.WriteString("func RegisterAll(router *gsf.Router, h AllHandlers) {\n")
	for _, f := range files {
		if len(findPairs(f.Messages)) > 0 {
			fmt.Fprintf(&sb, "\tRegister%sHandlers(router, h)\n", snakeToPascal(f.FileName))
		}
	}
	sb.WriteString("}\n")
	return sb.String()
}

func findPairs(messages []protoMsg) []string {
	reqMap := make(map[string]struct{})
	for _, m := range messages {
		if strings.HasSuffix(m.Name, "Req") {
			reqMap[strings.TrimSuffix(m.Name, "Req")] = struct{}{}
		}
	}
	var pairs []string
	for _, m := range messages {
		if strings.HasSuffix(m.Name, "Resp") {
			base := strings.TrimSuffix(m.Name, "Resp")
			if _, ok := reqMap[base]; ok {
				pairs = append(pairs, base)
			}
		}
	}
	return pairs
}

// generateTS 为前端(TS)生成接口定义。wire 是 JSON,字段名用 proto 原名(snake_case,
// 与 Go 端 json tag 对齐),类型按 JSON 映射。
func generateTS(f protoFile) string {
	var sb strings.Builder
	sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n\n")

	for _, e := range f.Enums {
		fmt.Fprintf(&sb, "export enum %s {\n", e.Name)
		for _, v := range e.Values {
			fmt.Fprintf(&sb, "  %s = %d,\n", v.Name, v.Value)
		}
		sb.WriteString("}\n\n")
	}

	// 消息类型常量(与 Go 端 MsgTypeX 对齐,前端按它路由)
	if f.TypeRange > 0 {
		routePrefix := "Route" + snakeToPascal(f.FileName)
		fmt.Fprintf(&sb, "export const %sMin = %d;\n", routePrefix, f.TypeStart)
		fmt.Fprintf(&sb, "export const %sMax = %d;\n\n", routePrefix, f.TypeStart+f.TypeRange-1)
	}
	for _, m := range f.Messages {
		fmt.Fprintf(&sb, "export const MsgType%s = %d;\n", m.Name, m.MsgType)
	}
	if len(f.Messages) > 0 {
		sb.WriteString("\n")
	}

	for _, m := range f.Messages {
		fmt.Fprintf(&sb, "export interface %s {\n", m.Name)
		for _, field := range m.Fields {
			fmt.Fprintf(&sb, "  %s: %s;\n", field.Name, field.TSType)
		}
		sb.WriteString("}\n\n")
	}
	return sb.String()
}

func snakeToPascal(s string) string {
	parts := strings.Split(s, "_")
	var result strings.Builder
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		runes := []rune(p)
		runes[0] = unicode.ToUpper(runes[0])
		result.WriteString(string(runes))
	}
	return result.String()
}
