# Executável

Este pacote contém o servidor local do Gideões Dashboard. O diretório de dados é opcional: um usuário pode importar relatórios pela tela de extração.

```sh
go run ./cmd/auditoria --db gideoes.sqlite --open=true
```

`--self-test` valida a inicialização sem iniciar o servidor.
