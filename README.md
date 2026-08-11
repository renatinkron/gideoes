# Gideões Dashboard

Aplicação local em Go para importar relatórios do portal Gideões em SQLite e servir uma interface web para consultas, filtros, planejamento e conciliação.

## Executar

```sh
go run ./cmd/auditoria --db gideoes.sqlite --port 8090 --open=true
```

O botão de importação permite informar usuário, senha, campo e intervalo de exercícios. As credenciais são usadas apenas na sessão HTTPS e não são gravadas. A consulta é somente leitura.

Também é possível importar uma pasta já baixada:

```sh
go run ./cmd/auditoria --db gideoes.sqlite --data ./campo_859 --open=true
```

## Testes e build

```sh
go test ./cmd/auditoria
go build -o gideoes ./cmd/auditoria
```

O workflow em `.github/workflows/build.yml` gera executáveis para Linux, macOS Intel/Apple Silicon e Windows. Em tags `v*`, os arquivos são publicados como release do GitHub.

## Dados

Relatórios e bancos locais ficam fora do Git por segurança e privacidade. A aplicação começa vazia em um clone novo; importe os dados pelo próprio navegador.
