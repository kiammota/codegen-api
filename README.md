# Codegen API

## O que é o Codegen API

O **Codegen API** é um serviço centralizado para gerar, armazenar temporariamente e validar códigos numéricos de uso único. Várias aplicações podem compartilhar a mesma instalação sem compartilhar o espaço de códigos ou as credenciais.

O isolamento é feito por duas dimensões:

- `service` identifica a aplicação consumidora autenticada (por exemplo, `gavion`, `virtualstore` ou `hall-de-membros`).
- `owner` identifica o usuário, dispositivo, sessão ou entidade dentro daquela aplicação.

A chave lógica de um código é `(service, owner)`. Portanto, `owner=user-123` no Gavion não interfere em `owner=user-123` no VirtualStore. O consumidor **não envia `service` nos contratos de códigos**: o servidor obtém esse valor da API key autenticada. Isso impede que uma aplicação escolha o namespace de outra.

O Codegen não é um serviço de autenticação de usuários finais. Ele não guarda senhas, perfis ou sessões de login. A aplicação consumidora continua responsável por sua identidade e suas regras de negócio; o Codegen fornece códigos temporários e validação de uso único.

## Conceitos e campos

### Campos enviados pelos consumidores

| Campo | Onde | Significado |
|---|---|---|
| `service` | Determinado pela API key; aparece nas respostas | Nome do serviço consumidor. Não é aceito no corpo de `/codegen`. |
| `owner` | Criação, validação e exclusão | Identificador estável da entidade dentro do serviço. Pode ser GUID, ID de usuário ou ID de dispositivo. |
| `digits` | Geração | Quantidade exata de dígitos do código. Zeros à esquerda são válidos. |
| `expiration_seconds` | Criação (opcional) | Validade em segundos. Quando omitido, usa `default_expiration_seconds`. |
| `code` | Validação | Código numérico que será validado. Zeros à esquerda fazem parte do valor. |
| `api_key` | Apenas criação/rotação administrativa | Credencial secreta emitida para um serviço. É exibida uma única vez e deve ser guardada pelo consumidor. |

### Campos retornados ou mantidos pelo sistema

| Campo | Significado |
|---|---|
| `expires_at` | Data/hora UTC em que o código deixa de ser válido. |
| `attempts` | Quantidade de validações incorretas para o código atual. |
| `max_attempts` | Limite configurado para tentativas incorretas. Ao atingir o limite, o código é removido. |
| `generation` | Identificador interno de uma emissão específica. Protege contra remoção acidental de um código novo por uma validação antiga concorrente. Não é exposto pela API. |
| `consumed` | Estado interno que impede validar o mesmo código duas vezes. Códigos válidos são removidos após a validação. |
| `description` | Descrição administrativa opcional de um serviço. |
| `key_hash` | SHA-256 da API key, armazenado na coleção `services`. A chave original nunca é persistida nem listada. |
| `active` | Indica se a credencial do serviço pode autenticar novas requisições. |
| `created_at` / `updated_at` | Datas UTC de criação e última alteração do cadastro do serviço. |
| `_id` | Identificador interno do MongoDB. Na coleção `services`, é o slug do serviço; em códigos novos, é gerado pelo MongoDB e não substitui o par lógico `(service, owner)`. |

Cada serviço possui uma API key própria. A chave completa é mostrada apenas na criação ou rotação; no MongoDB é armazenado somente seu SHA-256. A credencial administrativa é independente das credenciais dos serviços.

## Contratos HTTP

Todas as respostas JSON usam `Content-Type: application/json`. Corpos JSON são estritos: campos desconhecidos são rejeitados. As rotas de consumo exigem `Authorization: Bearer <SERVICE_API_KEY>`; as rotas `/admin/*` e `/metrics` exigem `Authorization: Bearer <CODEGEN_ADMIN_TOKEN>`.

### Saúde

`GET /codegen` — público, próprio para health checks.

Resposta `200`:

```json
{"status":"ok"}
```

Resposta `503` quando o MongoDB não estiver acessível:

```json
{"status":"unavailable"}
```

### Gerar código sem armazenar

`POST /codegen/raw` — exige API key de serviço.

Requisição:

```json
{"digits": 6}
```

Resposta `200`:

```json
{"service":"gavion","code":"084291"}
```

O código não é persistido e não pode ser validado pelo endpoint `/codegen/validate`.

### Criar ou substituir código

`POST /codegen` — exige API key de serviço. Existe no máximo um código ativo por par `(service, owner)`. Uma nova emissão substitui a anterior e zera as tentativas.

Requisição:

```json
{
  "owner":"user-guid-123",
  "digits":6,
  "expiration_seconds":300
}
```

`expiration_seconds` é opcional. Resposta `201`:

```json
{
  "service":"gavion",
  "owner":"user-guid-123",
  "code":"084291",
  "expires_at":"2026-12-11T20:05:00Z"
}
```

### Validar código

`POST /codegen/validate` — exige API key de serviço.

Requisição:

```json
{"owner":"user-guid-123","code":"084291"}
```

Resposta `200` para código válido ou inválido:

```json
{"service":"gavion","owner":"user-guid-123","valid":true}
```

Um código correto é consumido e só pode ser validado uma vez. Código incorreto incrementa `attempts`; ao atingir `max_attempts`, o código é removido. Código expirado, inexistente, consumido ou de outro serviço retorna `valid:false`.

### Excluir código

`DELETE /codegen/{owner}` — exige API key de serviço. A exclusão é limitada ao serviço autenticado.

- `204`: código removido.
- `404`: não existe código para esse `owner` dentro do serviço autenticado.
- `400`: identificador inválido.

### Administração de serviços

As rotas administrativas usam apenas `CODEGEN_ADMIN_TOKEN`; uma API key de serviço não tem permissão administrativa.

`POST /admin/services` cria um serviço:

```json
{"service":"gavion","description":"Autenticação e contas"}
```

Resposta `201` (a API key é exibida uma única vez):

```json
{
  "service":"gavion",
  "description":"Autenticação e contas",
  "active":true,
  "api_key":"cg_live_<secret>",
  "created_at":"2026-12-11T20:00:00Z"
}
```

`GET /admin/services` lista nome, descrição, estado e datas. Nunca retorna API keys ou hashes.

`POST /admin/services/{service}/rotate-key` gera uma nova credencial e invalida a anterior imediatamente. A resposta contém a nova `api_key`, mostrada apenas nessa operação.

`DELETE /admin/services/{service}` revoga a credencial. Os códigos existentes permanecem armazenados até serem consumidos, removidos ou expirarem, mas deixam de ser acessíveis pela credencial revogada. A rotação pode reativar o serviço.

Regras para o nome de serviço: slug minúsculo com letras, números e hífens; entre 1 e 64 caracteres. O slug `legacy` é o namespace dos registros migrados; cadastre esse serviço pela API administrativa para emitir uma credencial que consiga acessá-los.

### Erros

Os erros seguem o formato `{"error":"mensagem"}`. Códigos principais: `400` contrato/campo inválido, `401` credencial ausente ou inválida, `404` recurso inexistente, `409` serviço já cadastrado, `413` corpo acima do limite, `500` falha de geração criptográfica e `503` indisponibilidade de armazenamento/autenticação.

## Executar com Docker Compose

O Compose sobe MongoDB 8 com autenticação, TLS obrigatório, volumes persistentes e sem publicar a porta do banco no host. Um inicializador gera uma CA local e certificado com SAN para `mongodb` e `localhost`. Outro serviço de bootstrap compartilha o namespace de rede do MongoDB, cria o usuário administrativo inicial pelo mecanismo de localhost exception do MongoDB e depois cria um usuário da aplicação com apenas `readWrite` no banco `codegen-codes`.

1. Copie `.env.example` para `.env`.
2. Gere segredos independentes, por exemplo com `openssl rand -hex 32`, e substitua todos os valores `replace-with-...`.
3. Suba a stack:

```bash
docker compose up -d --build
```

Por padrão, a API fica acessível apenas no host em `http://127.0.0.1:3060`. O MongoDB não possui `ports:` e só é acessível pela rede interna do Compose. Os dados e certificados são mantidos em volumes nomeados. Guarde `.env` fora do controle de versão.

### Publicação com TLS e rate limiting

Para expor a API à internet, use o serviço Nginx incluído como borda. Crie `deploy/nginx/certs/`, configure um certificado TLS válido (por exemplo, emitido pelo Let's Encrypt) e coloque os arquivos `fullchain.pem` e `privkey.pem` nesse diretório. Depois inicie o perfil de borda:

```bash
docker compose --profile edge up -d --build
```

O Nginx publica as portas 80/443, redireciona HTTP para HTTPS e aplica limite de 10 requisições por segundo por IP, com burst de 20. A API continua publicada no host somente em `127.0.0.1:3060`; não publique essa porta em interfaces externas. Ajuste `server_name` e a política de rate limiting em `deploy/nginx/default.conf` para o seu domínio e tráfego. O diretório de certificados não deve ser versionado.

Para criar a primeira credencial de serviço, use o token administrativo:

```bash
curl -X POST http://localhost:3060/admin/services \
  -H "Authorization: Bearer $CODEGEN_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"service":"gavion","description":"API de identidade"}'
```

Armazene a `api_key` retornada em um secret manager ou variável de ambiente do serviço consumidor. Não a inclua no código-fonte, logs ou repositório.

## MongoDB: estrutura, índices e permissões

Banco: `codegen-codes`.

Coleção `codes`: um documento por `(service, owner)`. Campos persistidos: `service`, `owner`, `code`, `expires_at`, `attempts`, `generation` e `consumed`. Um exemplo simplificado:

```javascript
{
  _id: ObjectId("..."),
  service: "gavion",
  owner: "user-guid-123",
  code: "084291",
  expires_at: ISODate("2026-12-11T20:05:00Z"),
  attempts: 0,
  generation: "...",
  consumed: false
}
```

Coleção `services`: um documento por consumidor. `_id` é o slug e `key_hash` guarda apenas o digest da credencial:

```javascript
{
  _id: "gavion",
  description: "Autenticação e contas",
  key_hash: "<sha256-base64url>",
  active: true,
  created_at: ISODate("2026-12-11T20:00:00Z"),
  updated_at: ISODate("2026-12-11T20:00:00Z")
}
```

Índices:

- `{service: 1, owner: 1}` único: garante um código ativo por dono dentro de cada serviço.
- `{expires_at: 1}` TTL: solicita a remoção automática de registros expirados. A limpeza TTL do MongoDB é assíncrona; a validação também verifica a expiração no próprio filtro.

Coleção `services`: cadastro de consumidores. `_id` contém o slug do serviço; `key_hash` contém SHA-256 da API key; `active`, `description`, `created_at` e `updated_at` guardam metadados. `key_hash` possui índice único.

O usuário MongoDB usado pela API tem apenas `readWrite` em `codegen-codes`. Credenciais root são usadas exclusivamente pelo bootstrap/health check. A aplicação conecta com TLS validando a CA montada como somente leitura. O MongoDB não expõe porta no host.

## Migração da versão anterior

Na primeira inicialização da nova versão, os documentos antigos da coleção `codes` que ainda não possuem `service` são migrados automaticamente para `service: "legacy"`; o valor anterior de `_id` é convertido em `owner`, preservando `code`, `expires_at` e `attempts`. O índice composto é criado depois da migração.

A antiga variável `CODEGEN_API_TOKEN` deixa de autenticar chamadas. Depois do deploy, crie o serviço `legacy` usando a credencial administrativa e configure a API key retornada no consumidor que ainda precisa validar códigos antigos. Novas aplicações devem receber seus próprios slugs e credenciais. Não remova o volume antigo do MongoDB durante a migração.

## Configuração operacional

A configuração de limites é criada automaticamente em `codegen.toml` no diretório de configuração do usuário. Exemplo:

```toml
[limits]
max_digits = 128
min_digits = 6
max_owner_length = 4096
max_attempts = 5
default_expiration_seconds = 300
max_expiration_seconds = 2592000
max_body_bytes = 1048576
```

Variáveis de ambiente:

| Variável | Obrigatória | Uso |
|---|---|---|
| `MONGODB_URI` | Sim | URI MongoDB autenticada. Em produção deve habilitar TLS e validar a CA. |
| `CODEGEN_ADMIN_TOKEN` | Sim | Segredo administrativo com pelo menos 32 caracteres. |
| `CODEGEN_ADDR` | Não | Endereço HTTP; padrão `:3060`. |
| `CODEGEN_CONFIG` | Não | Caminho alternativo do `codegen.toml`. |

Logs são JSON estruturado via `slog`. O endpoint Prometheus `GET /metrics` exige token administrativo e expõe contagens/durações por método, rota, serviço e status. O gauge `codegen_http_requests_in_flight` exclui a própria requisição de scrape.

## Desenvolvimento e testes

```bash
cd src
go test -race ./...
```

Os testes unitários usam um store em memória. `store_integration_test.go` executa contra MongoDB real quando `CODEGEN_TEST_MONGODB_URI` estiver definido e valida índices, isolamento por serviço e migração `legacy`. O GitHub Actions inicia MongoDB 8 com TLS obrigatório e executa a suíte com `-race` em cada push e pull request. A CI também valida a configuração do Docker Compose e constrói a imagem da API.

## Segurança

Consulte [SECURITY.md](SECURITY.md) para comunicação responsável de vulnerabilidades. Nunca compartilhe `.env`, API keys, `CODEGEN_ADMIN_TOKEN`, credenciais MongoDB ou certificados privados.
