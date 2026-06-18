// protogen 代码生成工具
// 根据 proto 文件自动生成：
//   1. 消息结构体（Go struct）
//   2. 消息类型常量
//   3. Handler 接口（每个 proto 文件一个接口）
//   4. 自动注册代码
//
// 用法:
//   # 单文件
//   go run ./examples/protogen -input=examples/proto/game.proto -outdir=examples/gen -package=gen
//
//   # 整个目录（所有 .proto 文件）
//   go run ./examples/protogen -input=examples/proto/ -outdir=examples/gen -package=gen
//
//   # 多文件（逗号分隔）
//   go run ./examples/protogen -input=examples/proto/game.proto,proto/social.proto -outdir=examples/gen -package=gen

package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var (
	inputPath = flag.String("input", "", "proto file, comma-separated files, or directory")
	outDir    = flag.String("outdir", "gen", "output directory")
	pkgName   = flag.String("package", "gen", "package name for generated code")
	startType = flag.Int("start", 10, "starting message type number (0-9 reserved)")
	tsOutDir  = flag.String("ts-out", "", "if set, also emit TypeScript interfaces (.ts) to this dir")
)

type protoField struct {
	ProtoType  string
	Name       string
	Tag        int
	IsRepeated bool
}

type protoMsg struct {
	Name    string
	Fields  []protoField
	MsgType int
}

type protoFile struct {
	FileName  string
	Messages  []protoMsg
	Enums     []protoEnum
	GoImports []string // go_import options declared in the file
}

func main() {
	flag.Parse()

	if *inputPath == "" {
		fmt.Println("Usage: protogen -input=<proto_file|dir|file1,file2> [-outdir=gen] [-package=gen] [-start=10]")
		os.Exit(1)
	}

	// 解析输入：可以是目录、逗号分隔文件列表、或单文件
	protoFiles := resolveInputFiles(*inputPath)
	if len(protoFiles) == 0 {
		fmt.Println("No .proto files found")
		os.Exit(1)
	}

	// 全局类型计数器（跨文件递增，确保不冲突）
	typeCounter := *startType

	// 解析所有 proto 文件
	var files []protoFile
	for _, path := range protoFiles {
		msgs, enums, goImports := parseProto(path, &typeCounter)
		baseName := strings.TrimSuffix(filepath.Base(path), ".proto")
		files = append(files, protoFile{FileName: baseName, Messages: msgs, Enums: enums, GoImports: goImports})
	}

	os.MkdirAll(*outDir, 0o755)

	// 为每个 proto 文件生成独立的 messages 和 handlers 文件
	for _, f := range files {
		if len(f.Messages) == 0 {
			continue
		}

		// messages_<name>.go
		msgsCode := generateMessages(f)
		msgsPath := filepath.Join(*outDir, fmt.Sprintf("messages_%s.go", f.FileName))
		os.WriteFile(msgsPath, []byte(msgsCode), 0o644)
		fmt.Printf("Generated: %s (%d structs)\n", msgsPath, len(f.Messages))

		// handlers_<name>.go
		handlersCode := generateHandlers(f)
		handlersPath := filepath.Join(*outDir, fmt.Sprintf("handlers_%s.go", f.FileName))
		os.WriteFile(handlersPath, []byte(handlersCode), 0o644)
		fmt.Printf("Generated: %s\n", handlersPath)

		// 可选:TypeScript 接口(前端共用同一份 .proto,JSON wire)
		if *tsOutDir != "" {
			os.MkdirAll(*tsOutDir, 0o755)
			tsCode := generateTS(f)
			tsPath := filepath.Join(*tsOutDir, fmt.Sprintf("%s.ts", f.FileName))
			os.WriteFile(tsPath, []byte(tsCode), 0o644)
			fmt.Printf("Generated: %s\n", tsPath)
		}
	}

	// 生成总的 register.go：聚合所有接口的注册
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

// resolveInputFiles 解析输入路径
func resolveInputFiles(input string) []string {
	// 检查是否是目录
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

	// 逗号分隔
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

var (
	msgStartRegex  = regexp.MustCompile(`^\s*message\s+(\w+)\s*\{`)
	enumStartRegex = regexp.MustCompile(`^\s*enum\s+(\w+)\s*\{`)
	enumValueRegex = regexp.MustCompile(`^\s*(\w+)\s*=\s*(\d+)`)
	fieldRegex     = regexp.MustCompile(`^\s*(repeated\s+)?([\w.]+)\s+(\w+)\s*=\s*(\d+)`)
	typeStartRegex = regexp.MustCompile(`option\s+type_start\s*=\s*(\d+)`)
	goImportRegex  = regexp.MustCompile(`option\s+go_import\s*=\s*"([^"]+)"`)
)

// protoEnum parsed enum
type protoEnum struct {
	Name   string
	Values []enumValue
}

type enumValue struct {
	Name  string
	Value int
}

func parseProto(path string, typeCounter *int) ([]protoMsg, []protoEnum, []string) {
	f, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error opening %s: %v\n", path, err)
		return nil, nil, nil
	}
	defer f.Close()

	var messages []protoMsg
	var enums []protoEnum
	var goImports []string
	scanner := bufio.NewScanner(f)
	var currentMsg *protoMsg
	var currentEnum *protoEnum

	for scanner.Scan() {
		line := scanner.Text()

		// option type_start = N; 支持每个文件指定起始消息类型编号
		if strings.HasPrefix(strings.TrimSpace(line), "option type_start") {
			if matches := typeStartRegex.FindStringSubmatch(line); len(matches) >= 2 {
				val := 0
				fmt.Sscanf(matches[1], "%d", &val)
				if val > 0 {
					*typeCounter = val
				}
			}
			continue
		}

		// option go_import = "path/to/pkg"; 声明外部 Go 包导入
		if strings.HasPrefix(strings.TrimSpace(line), "option go_import") {
			if matches := goImportRegex.FindStringSubmatch(line); len(matches) >= 2 {
				goImports = append(goImports, matches[1])
			}
			continue
		}

		// enum 结束
		if currentEnum != nil && strings.Contains(line, "}") {
			enums = append(enums, *currentEnum)
			currentEnum = nil
			continue
		}

		// message 结束
		if currentMsg != nil && strings.Contains(line, "}") {
			currentMsg.MsgType = *typeCounter
			*typeCounter++
			messages = append(messages, *currentMsg)
			currentMsg = nil
			continue
		}

		// enum 开始
		if matches := enumStartRegex.FindStringSubmatch(line); len(matches) >= 2 {
			currentEnum = &protoEnum{Name: matches[1]}
			continue
		}

		// message 开始
		if matches := msgStartRegex.FindStringSubmatch(line); len(matches) >= 2 {
			currentMsg = &protoMsg{Name: matches[1]}
			continue
		}

		// enum value
		if currentEnum != nil {
			if matches := enumValueRegex.FindStringSubmatch(line); len(matches) >= 3 {
				val := 0
				fmt.Sscanf(matches[2], "%d", &val)
				currentEnum.Values = append(currentEnum.Values, enumValue{Name: matches[1], Value: val})
			}
			continue
		}

		// message field
		if currentMsg != nil {
			if matches := fieldRegex.FindStringSubmatch(line); len(matches) >= 5 {
				tag := 0
				fmt.Sscanf(matches[4], "%d", &tag)
				currentMsg.Fields = append(currentMsg.Fields, protoField{
					ProtoType:  matches[2],
					Name:       matches[3],
					Tag:        tag,
					IsRepeated: strings.TrimSpace(matches[1]) == "repeated",
				})
			}
		}
	}

	return messages, enums, goImports
}

func generateMessages(f protoFile) string {
	var sb strings.Builder
	sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n")
	sb.WriteString(fmt.Sprintf("package %s\n\n", *pkgName))

	// 判断是否需要 import（有外部类型引用时）
	if len(f.GoImports) > 0 {
		sb.WriteString("import (\n")
		for _, imp := range f.GoImports {
			sb.WriteString(fmt.Sprintf("\t%q\n", imp))
		}
		sb.WriteString(")\n\n")
	}

	// 生成 enum
	for _, e := range f.Enums {
		sb.WriteString(fmt.Sprintf("type %s int32\n\n", e.Name))
		sb.WriteString("const (\n")
		for _, v := range e.Values {
			sb.WriteString(fmt.Sprintf("\t%s_%s %s = %d\n", e.Name, v.Name, e.Name, v.Value))
		}
		sb.WriteString(")\n\n")
	}

	// 生成 struct
	for _, m := range f.Messages {
		sb.WriteString(fmt.Sprintf("type %s struct {\n", m.Name))
		for _, field := range m.Fields {
			goType := protoToGoType(field.ProtoType)
			jsonTag := field.Name
			// 外部类型引用（含 .）使用指针切片语义
			isExternal := strings.Contains(field.ProtoType, ".")
			if field.IsRepeated {
				if isExternal {
					goType = "[]*" + goType
				} else {
					goType = "[]" + goType
				}
			} else if isExternal {
				goType = "*" + goType
			}
			goName := snakeToPascal(field.Name)
			sb.WriteString(fmt.Sprintf("\t%s %s `json:\"%s\"`\n", goName, goType, jsonTag))
		}
		sb.WriteString("}\n\n")
	}
	return sb.String()
}

func generateHandlers(f protoFile) string {
	var sb strings.Builder
	sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n")
	sb.WriteString(fmt.Sprintf("package %s\n\n", *pkgName))
	sb.WriteString("import \"server-base/gsf\"\n\n")

	// 常量
	sb.WriteString(fmt.Sprintf("// %s 消息类型\n", snakeToPascal(f.FileName)))
	sb.WriteString("const (\n")
	for _, m := range f.Messages {
		sb.WriteString(fmt.Sprintf("\tMsgType%s uint16 = %d\n", m.Name, m.MsgType))
	}
	sb.WriteString(")\n\n")

	// 找 Req/Resp 配对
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

	// 接口名：文件名 PascalCase + "Handler"
	interfaceName := snakeToPascal(f.FileName) + "Handler"

	sb.WriteString(fmt.Sprintf("// %s 业务层需要实现的接口\n", interfaceName))
	sb.WriteString(fmt.Sprintf("type %s interface {\n", interfaceName))
	for _, p := range pairs {
		sb.WriteString(fmt.Sprintf("\tHandle%s(s *gsf.Session, req *%s) (*%s, error)\n",
			p.baseName, p.reqName, p.respName))
	}
	sb.WriteString("}\n\n")

	// 注册函数
	registerFn := "Register" + snakeToPascal(f.FileName) + "Handlers"
	sb.WriteString(fmt.Sprintf("// %s 注册 %s 的所有 handler\n", registerFn, f.FileName))
	sb.WriteString(fmt.Sprintf("func %s(router *gsf.Router, h %s) {\n", registerFn, interfaceName))
	for _, p := range pairs {
		handlerFn := "handle" + p.baseName + "Req"
		sb.WriteString(fmt.Sprintf("\trouter.Handle(MsgType%s, %s(h))\n", p.reqName, handlerFn))
	}
	sb.WriteString("}\n\n")

	// 为每个 pair 生成命名 handler 函数
	for _, p := range pairs {
		handlerFn := "handle" + p.baseName + "Req"
		sb.WriteString(fmt.Sprintf("func %s(h %s) gsf.HandlerFunc {\n", handlerFn, interfaceName))
		sb.WriteString("\treturn func(s *gsf.Session, msg *gsf.Msg) {\n")
		sb.WriteString(fmt.Sprintf("\t\treq := &%s{}\n", p.reqName))
		sb.WriteString("\t\tif err := s.Codec().Unmarshal(msg.Data, req); err != nil {\n")
		sb.WriteString("\t\t\tgsf.SendError(s, gsf.ErrCodeInvalidMsg, \"unmarshal failed\")\n")
		sb.WriteString("\t\t\treturn\n")
		sb.WriteString("\t\t}\n")
		sb.WriteString("\t\tif err := gsf.ValidateStruct(req); err != nil {\n")
		sb.WriteString("\t\t\tgsf.SendError(s, gsf.ErrCodeBadRequest, err.Error())\n")
		sb.WriteString("\t\t\treturn\n")
		sb.WriteString("\t\t}\n")
		sb.WriteString(fmt.Sprintf("\t\tresp, err := h.Handle%s(s, req)\n", p.baseName))
		sb.WriteString("\t\tif err != nil {\n")
		sb.WriteString("\t\t\tgsf.SendError(s, gsf.ErrCodeInternal, err.Error())\n")
		sb.WriteString("\t\t\treturn\n")
		sb.WriteString("\t\t}\n")
		sb.WriteString(fmt.Sprintf("\t\ts.SendProto(MsgType%s, resp)\n", p.respName))
		sb.WriteString("\t}\n")
		sb.WriteString("}\n\n")
	}

	return sb.String()
}

// generateRegisterAll 生成聚合注册文件
func generateRegisterAll(files []protoFile) string {
	var sb strings.Builder
	sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n")
	sb.WriteString(fmt.Sprintf("package %s\n\n", *pkgName))
	sb.WriteString("import \"server-base/gsf\"\n\n")

	// AllHandlers 聚合接口
	sb.WriteString("// AllHandlers 聚合所有 proto 文件的 handler 接口\n")
	sb.WriteString("// 如果业务层想一个 struct 实现所有接口，可以组合这个\n")
	sb.WriteString("type AllHandlers interface {\n")
	for _, f := range files {
		pairs := findPairs(f.Messages)
		if len(pairs) > 0 {
			sb.WriteString(fmt.Sprintf("\t%sHandler\n", snakeToPascal(f.FileName)))
		}
	}
	sb.WriteString("}\n\n")

	// RegisterAll 一键注册
	sb.WriteString("// RegisterAll 一键注册所有 handler\n")
	sb.WriteString("func RegisterAll(router *gsf.Router, h AllHandlers) {\n")
	for _, f := range files {
		pairs := findPairs(f.Messages)
		if len(pairs) > 0 {
			registerFn := "Register" + snakeToPascal(f.FileName) + "Handlers"
			sb.WriteString(fmt.Sprintf("\t%s(router, h)\n", registerFn))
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

func protoToGoType(pt string) string {
	switch pt {
	case "float":
		return "float32"
	case "double":
		return "float64"
	case "int32", "sint32", "sfixed32":
		return "int32"
	case "int64", "sint64", "sfixed64":
		return "int64"
	case "uint32", "fixed32":
		return "uint32"
	case "uint64", "fixed64":
		return "uint64"
	case "bool":
		return "bool"
	case "string":
		return "string"
	case "bytes":
		return "[]byte"
	default:
		return pt
	}
}

// generateTS 为前端(TS)生成接口定义。wire 是 JSON,所以字段名用 proto 原名(snake_case,
// 与 Go 端 json tag 对齐),类型按 JSON 映射。
func generateTS(f protoFile) string {
	var sb strings.Builder
	sb.WriteString("// Code generated by protogen. DO NOT EDIT.\n\n")

	// enum
	for _, e := range f.Enums {
		sb.WriteString(fmt.Sprintf("export enum %s {\n", e.Name))
		for _, v := range e.Values {
			sb.WriteString(fmt.Sprintf("  %s = %d,\n", v.Name, v.Value))
		}
		sb.WriteString("}\n\n")
	}

	// 消息类型常量(与 Go 端 MsgTypeX 对齐,前端按它路由)
	for _, m := range f.Messages {
		sb.WriteString(fmt.Sprintf("export const MsgType%s = %d;\n", m.Name, m.MsgType))
	}
	if len(f.Messages) > 0 {
		sb.WriteString("\n")
	}

	// interface
	for _, m := range f.Messages {
		sb.WriteString(fmt.Sprintf("export interface %s {\n", m.Name))
		for _, field := range m.Fields {
			tsType := protoToTSType(field.ProtoType)
			if field.IsRepeated {
				tsType += "[]"
			}
			sb.WriteString(fmt.Sprintf("  %s: %s;\n", field.Name, tsType))
		}
		sb.WriteString("}\n\n")
	}
	return sb.String()
}

// protoToTSType 把 proto 标量/消息类型映射到 TS 类型(JSON wire)。
// 注意:int64/uint64 在 JSON 里是数字,JS number 超过 2^53 会丢精度——
// 真有超大整数(雪花 ID 等)时,应在 proto/Go 侧改成 string 上线。
func protoToTSType(pt string) string {
	switch pt {
	case "float", "double",
		"int32", "sint32", "sfixed32", "uint32", "fixed32",
		"int64", "sint64", "sfixed64", "uint64", "fixed64":
		return "number"
	case "bool":
		return "boolean"
	case "string", "bytes": // bytes 经 Go JSON 编码为 base64 字符串
		return "string"
	default:
		// 消息类型引用:本地用其名;带包前缀(如 gsf.X)取最后一段,按同名接口处理
		if i := strings.LastIndex(pt, "."); i >= 0 {
			return pt[i+1:]
		}
		return pt
	}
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
