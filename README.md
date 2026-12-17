# OpenJus 2.0 · Go

Consulta jurídica informativa. Confira sempre as fontes e o calendário do tribunal.
Esta branch mantém o código Python histórico para comparação. A execução abaixo usa apenas Go e SQLite.

## Instalação

Use Go 1.24 ou posterior com CGO e compilador C. Na raiz do projeto execute

```sh
go test -tags sqlite_fts5 ./...
go vet -tags sqlite_fts5 ./...
go build -tags sqlite_fts5 -ldflags="-s -w" -o openjus .
./openjus ingest
./openjus
```

Abra http://127.0.0.1:8000. O site está embutido. PORT ativa escuta pública. OPENJUS_ADDR define o endereço local.
Execute ./openjus mcp por stdio para consultar processos, explicar movimentos, pesquisar leis, sugerir conectores e estimar prazos.

## Dados e privacidade

O índice inicial inclui CDC, Código Civil e CPC conforme data/FONTE_LEIS.json. A versão consultada pode estar desatualizada.
O filtro vigentes=true exige situação explícita e pode excluir os três textos. A busca comum não certifica vigência.
Use LEIS_DIR para outra pasta Markdown com YAML, LEIS_DB_PATH para o índice e DB_PATH para os dados mutáveis.
O comando ingest substitui apenas o índice depois de concluir a leitura. Faça backup dos dois bancos antes de migrar.
O plano gratuito do Render usa disco efêmero. Créditos, ensino e histórico exigem volume persistente em produção.
Use uma instância por banco. O limite padrão de 60 requisições por minuto é por endereço remoto e pode ser compartilhado atrás de um proxy.

## Configuração

Defina variáveis no ambiente do processo, sem gravá-las no Git. O binário não carrega .env.
DATAJUD_API_KEY_FILE tem prioridade sobre DATAJUD_API_KEY e é relido a cada consulta.
Confira a [chave pública no CNJ](https://datajud-wiki.cnj.jus.br/api-publica/acesso/).
ADMIN_TOKEN protege /admin/pendentes, /admin/aprovar, /admin/chaves e /admin/creditos via X-Admin-Token.
O chat por regras funciona sem credenciais. OLLAMA_URL e OLLAMA_MODEL habilitam o modelo local.
FREE_LLM_BASE_URL, FREE_LLM_MODEL e FREE_LLM_API_KEY habilitam envio de perguntas sem resposta a um provedor externo. Evite dados pessoais.
O chat pago exige X-OpenJus-Key, ANTHROPIC_API_KEY e ANTHROPIC_MODEL. FREE_DAILY_TOKENS controla a franquia.
GET /api/status informa configuração. GET /api/saude confirma a versão.

## API

GET /api/cnj/{numero}, /api/processo/{numero}, /api/leis?q=consumidor&limite=5, /api/traduzir?movimento=despacho e /api/conectores.
POST /api/prazo recebe inicio, dias, dias_uteis e feriados_extras. POST /api/chat e /api/chat-llm recebem mensagens com role e content.
POST /api/ensinar recebe pergunta e resposta para aprovação. A consulta de respostas aprovadas usa correspondência exata.

