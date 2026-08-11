package main

import "testing"

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		"Clínicas / UBS":              "clinicas ubs",
		"Escritórios de Advocacia":    "escritorios de advocacia",
		"Médio / Bolso Azul":          "medio bolso azul",
		"ASSEMBLÉIA DE DEUS":          "assembleia de deus",
		"São Jorge / E.E. PARQUE":     "sao jorge e e parque",
		"Prisão / Cadeia":             "prisao cadeia",
		"Avenida José Abdulmassih, 1": "avenida jose abdulmassih 1",
	}
	for in, want := range cases {
		if got := normalizeName(in); got != want {
			t.Errorf("normalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStockKey(t *testing.T) {
	cases := map[string]string{
		"Bolso Azul / Médio":  "Bolso Azul",
		"Médio / Bolso Azul":  "Medio",
		"Bolso Azul":          "Bolso Azul",
		"Bolso Branco":        "Bolso Branco",
		"Médio (mesa)":        "Medio",
		"Médio Trilingue":     "Medio",
		"Bolso Branco / Azul": "Bolso Branco",
		"":                    "",
		"A confirmar":         "",
	}
	for in, want := range cases {
		if got := stockKey(in); got != want {
			t.Errorf("stockKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStockProduct(t *testing.T) {
	cases := map[string]string{
		"Bolso Azul":     "Bolso Azul",
		"Bolso Branco":   "Bolso Branco",
		"Médio (mesa)":   "Medio",
		"Médio Bilingue": "Medio",
		"Total geral":    "",
	}
	for in, want := range cases {
		if got := stockProduct(in); got != want {
			t.Errorf("stockProduct(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJoinParts(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"Rua X", "346", "São Jorge"}, "Rua X, 346, São Jorge"},
		{[]string{"Rua X", "", "São Jorge"}, "Rua X, São Jorge"},
		{[]string{"", "", ""}, ""},
		{[]string{"", "346", ""}, "346"},
		{[]string{"  ", "  ", "  "}, ""},
	}
	for _, c := range cases {
		if got := joinParts(c.in...); got != c.want {
			t.Errorf("joinParts(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestIsHeaderRow(t *testing.T) {
	dataRow := []any{"2026-06-12", "12/06/2026", "Escolas", "Tarde", "ESCOLA ESTADUAL DO PARQUE", "associado", "Bolso Azul: 408", "<button/>", "", "Rua Oswaldo Silvério da Silva", "346"}
	if isHeaderRow(dataRow) {
		t.Errorf("isHeaderRow(dataRow) = true, want false")
	}
	headerRow := []any{"Data", "Data", "Tipo", "Turno", "Nome", "Associado", "Quantidade", "Ação", "", "", ""}
	if !isHeaderRow(headerRow) {
		t.Errorf("isHeaderRow(headerRow) = false, want true")
	}
	headerRow2 := []any{"Data Distr.", "Data", "Tipo", "Turno", "Nome", "Associado", "Quantidade", "Ação"}
	if !isHeaderRow(headerRow2) {
		t.Errorf("isHeaderRow(headerRow2) = false, want true")
	}
}

func TestQuantityFrom(t *testing.T) {
	cases := map[string]int{
		"Bolso Azul: 408":            408,
		"":                           0,
		"Médio (mesa): 50":           50,
		"Bolso Azul: 100 Branco: 50": 150,
	}
	for in, want := range cases {
		if got := quantityFrom(in); got != want {
			t.Errorf("quantityFrom(%q) = %d, want %d", in, got, want)
		}
	}
}
