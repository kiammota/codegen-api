# Codegen API

API em Go para gerar códigos numéricos temporários, associados a um `owner`, e validá-los.

- Um `owner` tem **no máximo um código**. Gerar outro **substitui** o anterior.
- Armazenamento no MongoDB (banco `codegen-codes`, coleção `codes`), um documento por owner (`_id` = owner).
- A expiração é feita por um índice TTL do MongoDB; a validação também confere `expires_at`.
- Um código validado com sucesso é consumido (só funciona uma vez).

## Rodar

```bash
docker compose up --build -d        # API + MongoDB em http://localhost:3060
# ou, com um MongoDB já rodando:
cd src && go run .
```

| Variável | Padrão | |
|---|---|---|
| `CODEGEN_ADDR` | `:3060` | endereço HTTP |
| `MONGODB_URI` | `mongodb://localhost:27017` | conexão com o MongoDB |

## Endpoints

| Método | Rota | Corpo | Resposta |
|---|---|---|---|
| `GET` | `/codegen` | – | `200 {"status":"ok"}` |
| `POST` | `/codegen/raw` | `{"digits": 6}` | `200 {"code":"084291"}` (não guarda nada) |
| `POST` | `/codegen` | `{"owner":"user-123","digits":6,"expiration_seconds":300}` | `201 {"owner","code","expires_at"}` (substitui o código do owner) |
| `POST` | `/codegen/validate` | `{"owner":"user-123","code":"084291"}` | `200 {"valid":true\|false}` |
| `DELETE` | `/codegen/{owner}` | – | `204`, ou `404` se o owner não tem código |

Regras: `digits` de 1 a 128; `owner` de 1 a 4096 caracteres; `expiration_seconds` opcional (padrão 300, máximo 2592000 = 30 dias).
Erros: `400` entrada inválida, `503` MongoDB indisponível. O código é sempre uma string (preserva zeros à esquerda).

## Testes

```bash
cd src && go test ./...
```

Os testes usam um armazenamento em memória; não precisam de MongoDB.

## Segurança

Use HTTPS e coloque limite de tentativas (rate limit) na frente de `/codegen/validate` e proteja o acesso à API (ela não tem autenticação própria).
