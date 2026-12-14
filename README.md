# nao-pad

Versão pessoal e protegida por senha do dontpad, em um único binário Go + PostgreSQL (Neon).

## O que tem aqui

- **Anotações por URL** (`/caminho/da/nota`) com criação sob demanda e autosave com debounce (500 ms + `Cmd/Ctrl+S` + flush ao sair da aba).
- **Barra lateral** com alternância entre lista ordenada por `updated_at` (**Recentes**) e visualização em **Árvore** montada a partir dos paths.
- **Busca ao vivo com htmx** usando Full-Text Search em português no PostgreSQL (`tsvector` gerado com título peso A e conteúdo peso B, índice GIN, `websearch_to_tsquery` e `ts_headline`) combinada com `pg_trgm` para pedaços de palavras.
- **Autenticação simples e segura**: sem tabela de usuários; senha em `PASSWORD_HASH` (bcrypt), cookie de sessão assinado com HMAC-SHA256 (`HttpOnly`, `Secure`, `SameSite=Strict`, 30 dias), middleware protegendo tudo exceto `/login` e `/static/*`, rate limit por IP no login e validação do parâmetro `next` contra open redirect.
- **Sem build de frontend**: SSR com `html/template`, `embed` (inclusive `htmx.min.js`), CSS puro com tema claro/escuro automático.

## Desenvolvimento local

1. Gere o hash bcrypt da sua senha e uma chave para a sessão:

```bash
go run . -hash
go run . -gen-secret
```

2. Configure as variáveis de ambiente (usando seu banco no Neon ou Postgres local):

```bash
export DATABASE_URL="postgres://usuario:senha@host/neondb?sslmode=require"
export PASSWORD_HASH='$2a$12$...'
export SESSION_SECRET='...'
export COOKIE_SECURE=false
```

> Atenção às aspas simples em `PASSWORD_HASH` no shell para o `$` do hash bcrypt não ser expandido como variável.

3. Rode o servidor:

```bash
go run .
```

Na inicialização, as migrations em `internal/db/migrations/` são aplicadas automaticamente de forma sequencial e idempotente (`pg_trgm`, `unaccent`, configuração `portuguese_unaccent`, tabela `notes`, coluna `search_vector` e índices GIN).

## Deploy no Render + Neon

1. Crie um banco gratuito no [Neon](https://neon.tech) e copie a connection string (`DATABASE_URL`).
2. Suba este repositório no GitHub/GitLab.
3. No [Render](https://render.com), crie um novo **Blueprint** apontando para o repositório (usa `render.yaml` e `Dockerfile`) ou um **Web Service** com runtime Docker no plano Free.
4. Preencha as variáveis secretas no painel do Render:
   - `DATABASE_URL`: connection string do Neon
   - `PASSWORD_HASH`: saída de `go run . -hash`
   - `SESSION_SECRET`: gerado automaticamente pelo `render.yaml` (ou use `go run . -gen-secret`)
   - `COOKIE_SECURE`: `true`
   - `TRUST_PROXY`: `true`
5. O health check usa `/login`, mantendo todas as demais rotas protegidas.

## Testes e CI (GitHub Actions)

```bash
go test -race ./...
# Teste de integração contra Postgres real (FTS em português + pg_trgm):
go test -race -tags=integration ./internal/db/...
```

O workflow em `.github/workflows/ci.yml` executa automaticamente em `push` e `pull_request` na `main`:
- `gofmt`, `go vet`, `golangci-lint`, `go test -race`, `govulncheck` e validação do `Dockerfile`;
- testes de integração contra um container Postgres 16 (validando `schema.sql`, FTS em português e `pg_trgm`);
- disparo opcional do deploy no Render via `secrets.RENDER_DEPLOY_HOOK` (caso você desative o Auto-Deploy no painel do Render para publicar apenas quando o CI passar).
