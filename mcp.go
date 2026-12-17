package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"time"
)

func tool(name, desc, req string, optional map[string]string) obj {
	props := obj{}
	required := strings.Fields(req)
	for _, key := range required {
		typ := "string"
		if key == "dias" {
			typ = "integer"
		}
		props[key] = obj{"type": typ}
	}
	for key, typ := range optional {
		p := obj{"type": typ}
		if typ == "array" {
			p["items"] = obj{"type": "string"}
		}
		props[key] = p
	}
	return obj{"name": name, "description": desc, "inputSchema": obj{"type": "object", "properties": props, "required": required}}
}

var catalog = []obj{
	tool("consultar_processo", "Consulta pública no DataJud", "numero_cnj", nil),
	tool("calcular_prazo", "Estima prazo do CPC a partir de AAAA-MM-DD", "data_inicio dias", map[string]string{"dias_uteis": "boolean", "feriados_extras": "array"}),
	tool("buscar_legislacao", "Pesquisa o índice local", "consulta", map[string]string{"limite": "integer", "apenas_vigentes": "boolean"}),
	tool("explicar_movimento", "Explica uma movimentação", "nome_movimento", nil),
	tool("qual_conector_usar", "Sugere conector jurídico", "caso_de_uso", nil),
}

func call(ctx context.Context, db *sql.DB, name string, a obj) (any, bool) {
	get := func(k string) string { s, _ := a[k].(string); return s }
	switch name {
	case "consultar_processo":
		code, v := processo(ctx, db, get("numero_cnj"))
		return v, code != 200
	case "calcular_prazo":
		if a == nil {
			break
		}
		a["inicio"] = get("data_inicio")
		raw, _ := json.Marshal(a)
		code, v := calculate(bytes.NewReader(raw))
		return v, code != 200
	case "buscar_legislacao":
		n := 5
		if v, ok := a["limite"].(float64); ok {
			n = int(v)
		}
		if n < 1 || n > 20 || get("consulta") == "" {
			break
		}
		current, _ := a["apenas_vigentes"].(bool)
		v, e := search(ctx, get("consulta"), n, current)
		if e != nil {
			return "Índice indisponível", true
		}
		return v, false
	case "explicar_movimento":
		if v := explain(get("nome_movimento")); v != "" {
			return v, false
		}
		return "Termo ausente no glossário", false
	case "qual_conector_usar":
		q := strings.ToLower(get("caso_de_uso"))
		for _, pair := range [][2]string{{"csv", "lote_csv"}, {"lote", "lote_csv"}, {"pandas", "analise_dataframe"}, {"tjsp", "tjsp_esaj"}, {"mcp", "agente_mcp"}, {"agente", "agente_mcp"}} {
			if strings.Contains(q, pair[0]) {
				return connectors[pair[1]], false
			}
		}
		return connectors["crawler_generico"], false
	}
	return "Argumentos ou ferramenta inválidos", true
}
func mcp(db *sql.DB) {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(nil, 1<<20)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct {
				Name            string
				Arguments       obj
				ProtocolVersion string
			}
		}
		res := obj{"jsonrpc": "2.0", "id": nil}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			res["error"] = obj{"code": -32700, "message": "JSON inválido"}
			enc.Encode(res)
			continue
		}
		if req.ID == nil {
			continue
		}
		res["id"] = req.ID
		switch req.Method {
		case "initialize":
			v := req.Params.ProtocolVersion
			switch v {
			case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
			default:
				v = "2025-06-18"
			}
			res["result"] = obj{"protocolVersion": v, "capabilities": obj{"tools": obj{}}, "serverInfo": obj{"name": "openjus", "version": "2.0.0"}}
		case "ping":
			res["result"] = obj{}
		case "tools/list":
			res["result"] = obj{"tools": catalog}
		case "tools/call":
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			value, bad := call(ctx, db, req.Params.Name, req.Params.Arguments)
			cancel()
			s, ok := value.(string)
			if !ok {
				raw, _ := json.Marshal(value)
				s = string(raw)
			}
			res["result"] = obj{"content": []obj{{"type": "text", "text": s}}, "isError": bad}
		default:
			res["error"] = obj{"code": -32601, "message": "Método desconhecido"}
		}
		if enc.Encode(res) != nil {
			return
		}
	}
}
