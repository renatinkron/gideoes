package main

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed web
var webFS embed.FS

//go:embed seed
var seedFS embed.FS

type App struct {
	db      *sql.DB
	dataDir string
}

func main() {
	data := flag.String("data", "", "pasta opcional com relatórios para importação")
	dbPath := flag.String("db", "auditoria_gideoes.sqlite", "arquivo SQLite")
	port := flag.Int("port", 8090, "porta HTTP")
	open := flag.Bool("open", true, "abrir o navegador")
	selfTest := flag.Bool("self-test", false, "validar importação e sair")
	flag.Parse()
	db, err := sql.Open("sqlite", *dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	a := &App{db: db, dataDir: *data}
	if err := a.init(); err != nil {
		log.Fatal(err)
	}
	if err := a.importLocal(false); err != nil {
		log.Fatal(err)
	}
	if *selfTest {
		fmt.Println("self-test ok")
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", a.index)
	mux.HandleFunc("/app.js", a.staticAsset("web/app.js", "application/javascript; charset=utf-8"))
	mux.HandleFunc("/styles.css", a.staticAsset("web/styles.css", "text/css; charset=utf-8"))
	mux.HandleFunc("/api/summary", a.summary)
	mux.HandleFunc("/api/records", a.records)
	mux.HandleFunc("/api/types", a.types)
	mux.HandleFunc("/api/planning", a.planning)
	mux.HandleFunc("/api/config", a.config)
	mux.HandleFunc("/api/plans", a.plans)
	mux.HandleFunc("/api/plans.pdf", a.plansPDF)
	mux.HandleFunc("/api/place", a.place)
	mux.HandleFunc("/api/similar", a.similar)
	mux.HandleFunc("/api/duplicates-exact", a.duplicatesExact)
	mux.HandleFunc("/api/duplicates-exact.xlsx", a.duplicatesXLSX)
	mux.HandleFunc("/api/extract", a.extract)
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	go func() {
		time.Sleep(350 * time.Millisecond)
		if *open {
			openBrowser("http://" + addr)
		}
	}()
	log.Printf("Auditoria Go em http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
func (a *App) init() error {
	_, e := a.db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE IF NOT EXISTS records(id INTEGER PRIMARY KEY,kind TEXT,external_id TEXT DEFAULT '',exercise TEXT,source TEXT,name TEXT,address TEXT,type TEXT,status TEXT,date TEXT,quantity INTEGER DEFAULT 0,similarity REAL DEFAULT 0,difference INTEGER DEFAULT 0,line TEXT DEFAULT '',table_num INTEGER DEFAULT 0,stock_previous INTEGER DEFAULT 0,stock_received INTEGER DEFAULT 0,stock_distributed INTEGER DEFAULT 0,stock_reported INTEGER DEFAULT 0,stock_calculated INTEGER DEFAULT 0,stock_target INTEGER DEFAULT 0,stock_realized INTEGER DEFAULT 0,stock_sent INTEGER DEFAULT 0,stock_transfers INTEGER DEFAULT 0,stock_value REAL DEFAULT 0,raw TEXT NOT NULL); CREATE INDEX IF NOT EXISTS records_kind ON records(kind); CREATE TABLE IF NOT EXISTS settings(id INTEGER PRIMARY KEY CHECK(id=1),field TEXT NOT NULL DEFAULT '859',year_start TEXT NOT NULL DEFAULT '',year_end TEXT NOT NULL DEFAULT '',recess_start TEXT NOT NULL DEFAULT '',recess_end TEXT NOT NULL DEFAULT '',target_total INTEGER NOT NULL DEFAULT 0,monthly_target INTEGER NOT NULL DEFAULT 0,split_members INTEGER NOT NULL DEFAULT 0,target_gideons INTEGER NOT NULL DEFAULT 0,target_auxiliaries INTEGER NOT NULL DEFAULT 0,rules_json TEXT NOT NULL DEFAULT '{}',configured INTEGER NOT NULL DEFAULT 0); INSERT OR IGNORE INTO settings(id) VALUES(1);`)
	if e != nil {
		return e
	}
	for _, col := range []string{"external_id TEXT DEFAULT ''", "line TEXT DEFAULT ''", "table_num INTEGER DEFAULT 0", "stock_previous INTEGER DEFAULT 0", "stock_received INTEGER DEFAULT 0", "stock_distributed INTEGER DEFAULT 0", "stock_reported INTEGER DEFAULT 0", "stock_calculated INTEGER DEFAULT 0", "stock_target INTEGER DEFAULT 0", "stock_realized INTEGER DEFAULT 0", "stock_sent INTEGER DEFAULT 0", "stock_transfers INTEGER DEFAULT 0", "stock_value REAL DEFAULT 0"} {
		_, _ = a.db.Exec("ALTER TABLE records ADD COLUMN " + col)
	}
	_, _ = a.db.Exec("ALTER TABLE settings ADD COLUMN target_total INTEGER NOT NULL DEFAULT 0")
	_, _ = a.db.Exec(`CREATE TABLE IF NOT EXISTS plans(id INTEGER PRIMARY KEY AUTOINCREMENT, plan_key TEXT NOT NULL UNIQUE, plan_date TEXT, local_id TEXT, local_name TEXT, type TEXT, turn TEXT, quantity INTEGER DEFAULT 0, member_mode TEXT, status TEXT, note TEXT DEFAULT '')`)
	return a.normalizeHTMLFields()
}
func (a *App) normalizeHTMLFields() error {
	rows, err := a.db.Query("SELECT id,name,address,type,status,date,line FROM records")
	if err != nil {
		return err
	}
	type fix struct{ id int64 }
	updates := map[int64]map[string]string{}
	for rows.Next() {
		var id int64
		var name, address, typ, status, date, line string
		if rows.Scan(&id, &name, &address, &typ, &status, &date, &line) != nil {
			continue
		}
		changed := map[string]string{}
		if v := html.UnescapeString(name); v != name {
			changed["name"] = v
		}
		if v := html.UnescapeString(address); v != address {
			changed["address"] = v
		}
		if v := html.UnescapeString(typ); v != typ {
			changed["type"] = v
		}
		if v := html.UnescapeString(status); v != status {
			changed["status"] = v
		}
		if v := html.UnescapeString(date); v != date {
			changed["date"] = v
		}
		if v := html.UnescapeString(line); v != line {
			changed["line"] = v
		}
		if len(changed) > 0 {
			updates[id] = changed
		}
	}
	rows.Close()
	for id, changed := range updates {
		for col, v := range changed {
			if _, e := a.db.Exec("UPDATE records SET "+col+"=? WHERE id=?", v, id); e != nil {
				return e
			}
		}
	}
	return nil
}
func (a *App) importLocal(force bool) error {
	var existing int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM records").Scan(&existing); err == nil && existing > 0 && !force && a.dataDir == "" {
		return nil
	}
	dir := a.dataDir
	useEmbedded := dir == ""
	if !useEmbedded {
		if _, e := os.Stat(dir); e != nil {
			if force {
				return fmt.Errorf("pasta de dados não encontrada: %w", e)
			}
			useEmbedded = true
		}
	}
	if _, e := a.db.Exec("DELETE FROM records"); e != nil {
		return e
	}
	if useEmbedded {
		entries, e := seedFS.ReadDir("seed")
		if e != nil {
			return e
		}
		for _, entry := range entries {
			name := entry.Name()
			b, e := seedFS.ReadFile("seed/" + name)
			if e != nil {
				return e
			}
			switch {
			case strings.HasSuffix(name, ".json"):
				var v any
				if json.Unmarshal(b, &v) != nil {
					continue
				}
				if k := kindFor(name); k != "" {
					if e := a.insertJSON(k, name, v); e != nil {
						return e
					}
				}
			case strings.HasPrefix(name, "relatorio_detalhado_escrituras_") && strings.HasSuffix(name, ".html"):
				if err := a.importAnnualReportBytes(name, b); err != nil {
					return err
				}
			case name == "igrejas_extraidas.html":
				if err := a.importChurchesHTML(name, b); err != nil {
					return err
				}
			}
		}
		return nil
	}
	fs, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, p := range fs {
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		var v any
		if json.Unmarshal(b, &v) != nil {
			continue
		}
		k := kindFor(filepath.Base(p))
		if k != "" {
			if e := a.insertJSON(k, filepath.Base(p), v); e != nil {
				return e
			}
		}
	}
	htmlFiles, _ := filepath.Glob(filepath.Join(dir, "relatorio_detalhado_escrituras_*.html"))
	for _, p := range htmlFiles {
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		if err := a.importAnnualReportBytes(filepath.Base(p), b); err != nil {
			return err
		}
	}
	churchFiles, _ := filepath.Glob(filepath.Join(dir, "igrejas_extraidas.html"))
	for _, p := range churchFiles {
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		if err := a.importChurchesHTML(filepath.Base(p), b); err != nil {
			return err
		}
	}
	return nil
}
func kindFor(n string) string {
	switch {
	case strings.HasPrefix(n, "distribuicoes_"):
		return "distribuicoes"
	case strings.HasPrefix(n, "relatorio_detalhado_escrituras_"):
		return "distribuicoes_anuais"
	case strings.HasPrefix(n, "visitas_igrejas_"):
		return "visitas"
	case strings.HasPrefix(n, "pedidos_escrituras_"):
		return "pedidos"
	case strings.HasPrefix(n, "igrejas_a_visitar_"):
		return "visitas_pendentes"
	case strings.HasPrefix(n, "locais_sem_distribuicao_"):
		return "sem_distribuicao"
	case strings.HasPrefix(n, "igrejas_sem_apresentacao_"):
		return "igrejas_sem_apresentacao"
	case strings.HasPrefix(n, "igrejas_a_visitar_"):
		return "visitas_pendentes"
	case n == "locais_master.json":
		return "locais"
	case n == "locais_inativos.json":
		return "locais"
	case n == "igrejas_todos.json":
		return "igrejas"
	case n == "auditoria_duplicados_escolas.json":
		return "duplicados"
	case n == "confronto_locais_sem_distribuicao.json":
		return "confrontos"
	}
	return ""
}

// importChurchesHTML handles the portal's church report, which is returned as
// an HTML table rather than JSON. The portal already filters this response by
// the selected field; we preserve the source file for traceability.
func (a *App) importChurchesHTML(source string, b []byte) error {
	rows := regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`).FindAllSubmatch(b, -1)
	cellRE := regexp.MustCompile(`(?is)<td[^>]*>(.*?)</td>`)
	for _, row := range rows {
		cells := cellRE.FindAllSubmatch(row[1], -1)
		if len(cells) < 20 {
			continue
		}
		values := make([]string, len(cells))
		for i, cell := range cells {
			values[i] = cleanHTML(cell[1])
		}
		if values[6] == "" || strings.EqualFold(values[6], "ID") {
			continue
		}
		name, denomination := values[8], values[7]
		address := joinParts(values[12], values[13], values[14], values[15], values[16], values[17])
		status := values[19]
		raw, _ := json.Marshal(map[string]string{"id": values[6], "denominacao": denomination, "nome": name, "endereco": address, "status": status, "campo": values[5]})
		_, err := a.db.Exec("INSERT INTO records(kind,external_id,source,name,address,type,status,raw) VALUES(?,?,?,?,?,?,?,?)", "igrejas", values[6], source, name, address, denomination, status, string(raw))
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *App) importAnnualReportBytes(source string, b []byte) error {
	section := regexp.MustCompile(`(?is)DISTRIBUIÇÃO POR MÊS.*?<table[^>]*>(.*?)</table>`).FindSubmatch(b)
	if len(section) < 2 {
		return nil
	}
	rows := regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`).FindAllSubmatch(section[1], -1)
	exercise := exerciseFrom(source)
	for _, row := range rows {
		cells := regexp.MustCompile(`(?is)<t[dh][^>]*>(.*?)</t[dh]>`).FindAllSubmatch(row[1], -1)
		if len(cells) < 15 {
			continue
		}
		month := cleanHTML(cells[0][1])
		total := parseBRNumber(cleanHTML(cells[len(cells)-1][1]))
		if month == "Mês" {
			continue
		}
		braw, _ := json.Marshal(map[string]any{"exercicio": exercise, "mes": month, "total": total, "origem": source})
		_, err := a.db.Exec("INSERT INTO records(kind,exercise,source,name,type,quantity,raw) VALUES(?,?,?,?,?,?,?)", "distribuicoes_anuais", exercise, source, month, "Total de NTs (Gideões + Auxiliares)", total, string(braw))
		if err != nil {
			return err
		}
	}
	return a.importDetailedStock(source, b, exercise)
}

func (a *App) importDetailedStock(source string, b []byte, exercise string) error {
	tables := regexp.MustCompile(`(?is)<table[^>]*>.*?</table>`).FindAll(b, -1)
	if len(tables) < 3 {
		return nil
	}
	rows := regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`).FindAllSubmatch(tables[2], -1)
	for _, row := range rows {
		cells := regexp.MustCompile(`(?is)<t[dh][^>]*>(.*?)</t[dh]>`).FindAllSubmatch(row[1], -1)
		if len(cells) < 8 {
			continue
		}
		name := cleanHTML(cells[0][1])
		if name == "" || strings.EqualFold(name, "Tipo") || strings.EqualFold(name, "Total") {
			// O total geral é mantido como uma linha de conferência, mas não como estoque de produto.
			if strings.EqualFold(name, "Total") {
				name = "Total geral"
			} else {
				continue
			}
		}
		previous := parseBRNumber(cleanHTML(cells[1][1]))
		target := parseBRNumber(cleanHTML(cells[2][1]))
		realized := parseBRNumber(cleanHTML(cells[3][1]))
		sent := parseBRNumber(cleanHTML(cells[5][1]))
		transfers := parseBRNumber(cleanHTML(cells[6][1]))
		reported := parseBRNumber(cleanHTML(cells[7][1]))
		calculated := previous + sent + transfers - realized
		difference := reported - calculated
		value := 0.0
		if len(cells) > 8 {
			value, _ = strconv.ParseFloat(strings.ReplaceAll(strings.ReplaceAll(cleanHTML(cells[8][1]), ".", ""), ",", "."), 64)
		}
		raw, _ := json.Marshal(map[string]any{"produto": name, "exercicio": exercise, "estoque_inicial": previous, "alvo": target, "realizado": realized, "enviados_periodo": sent, "transferencias": transfers, "estoque_atual": reported, "estoque_calculado": calculated, "diferenca": difference, "valor": value})
		_, err := a.db.Exec("INSERT INTO records(kind,exercise,source,name,type,quantity,difference,stock_previous,stock_reported,stock_calculated,stock_target,stock_realized,stock_sent,stock_transfers,stock_value,raw) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", "estoque_detalhado", exercise, source, name, "Relatório detalhado", realized, difference, previous, reported, calculated, target, realized, sent, transfers, value, string(raw))
		if err != nil {
			return err
		}
	}
	return nil
}

func cleanHTML(b []byte) string {
	return strings.TrimSpace(html.UnescapeString(regexp.MustCompile(`(?is)<[^>]+>`).ReplaceAllString(string(b), "")))
}
func parseBRNumber(s string) int {
	s = strings.TrimSpace(strings.ReplaceAll(s, ".", ""))
	s = strings.ReplaceAll(s, ",", ".")
	n, _ := strconv.ParseFloat(s, 64)
	return int(n)
}

func (a *App) insertJSON(k, s string, v any) error {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	ex := exerciseFrom(s)
	for _, raw := range arr {
		b, _ := json.Marshal(raw)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		name, address, typ, status, date, line := "", "", "", "", "", ""
		externalID := ""
		qty, diff, tableNum := 0, 0, 0
		previous, received, distributed, reported, calculated := 0, 0, 0, 0, 0
		sim := 0.0
		if len(m) > 0 {
			externalID = first(m, "id", "ID", "ID IGREJA", "sem_distribuicao_id")
			if reportExercise := first(m, "exercicio"); reportExercise != "" {
				ex = reportExercise
			}
			name = first(m, "nome", "igr_nome", "Nome da Igreja", "NOME DA IGREJA", "item1_nome", "sem_distribuicao_nome")
			address = first(m, "logradouro", "endereco", "item1_endereco", "sem_distribuicao_endereco")
			if address == "" {
				address = joinParts(first(m, "Logradouro"), first(m, "Número"), first(m, "Bairro"))
			}
			typ = first(m, "descricao", "tipo_local", "tipo_inst", "tipo_entidade", "Denominação")
			status = first(m, "ativo_desc", "STATUS", "status", "Status da Igreja")
			date = first(m, "last_distr", "ultima_apresentacao", "Data", "exercicio")
			qty = number(m, "qde_distr")
			diff = number(m, "diferenca")
			sim = numberFloat(m, "similaridade_core")
			line = first(m, "linha")
			tableNum = number(m, "tabela")
			previous = number(m, "estoque_anterior")
			received = number(m, "recebidas")
			distributed = number(m, "distribuidas")
			reported = number(m, "estoque_final_informado")
			calculated = number(m, "estoque_final_calculado")
			if k == "inconsistencias" {
				date = ""
				name = line
				if i := strings.Index(line, "|"); i > 0 {
					name = strings.TrimSpace(line[:i])
				}
				typ = fmt.Sprintf("Tabela %d", tableNum)
				status = "Revisar"
			}
			if k == "visitas" {
				typ = first(m, "Detalhe")
				status = first(m, "Oferta")
			}
			if k == "pedidos" {
				name = first(m, "Destinatário", "Destinatario")
				date = first(m, "Data")
				typ = first(m, "NTs")
				status = first(m, "Status")
				qty = quantityFrom(first(m, "NTs"))
			}
			if k == "confrontos" {
				status = first(m, "ativo_correspondente_nome")
				line = first(m, "ativo_correspondente_id")
			}
		} else if row, ok := raw.([]any); ok && len(row) > 0 {
			date = text(row, 0)
			typ = text(row, 2)
			if strings.Contains(normalizeName(typ), "escola") {
				status = text(row, 3)
			}
			name = text(row, 4)
			address = joinParts(text(row, 9), text(row, 10))
			qty = quantityFrom(text(row, 7))
			if isHeaderRow(row) {
				continue
			}
		}
		name = html.UnescapeString(name)
		address = html.UnescapeString(address)
		typ = html.UnescapeString(typ)
		status = html.UnescapeString(status)
		date = html.UnescapeString(date)
		line = html.UnescapeString(line)
		if strings.Contains(strings.ToLower(name+" "+date), "nenhum registro encontrado") {
			continue
		}
		if k == "duplicados" {
			addressSimilarity := numberFloat(m, "similaridade_endereco")
			if sim < 75 && !(addressSimilarity >= 85 && sim >= 60) {
				continue
			}
		}
		_, e := a.db.Exec("INSERT INTO records(kind,external_id,exercise,source,name,address,type,status,date,quantity,similarity,difference,line,table_num,stock_previous,stock_received,stock_distributed,stock_reported,stock_calculated,raw) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", k, externalID, ex, s, name, address, typ, status, date, qty, sim, diff, line, tableNum, previous, received, distributed, reported, calculated, string(b))
		if e != nil {
			return e
		}
	}
	return nil
}

type planningSlot struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Address          string `json:"address"`
	Type             string `json:"type"`
	Turn             string `json:"turn"`
	Rule             string `json:"rule"`
	LastDate         string `json:"last_date"`
	Product          string `json:"product"`
	StockStatus      string `json:"stock_status"`
	DaysSince        int    `json:"days_since"`
	IntervalDays     int    `json:"interval_days"`
	PreviousQuantity int    `json:"previous_quantity"`
	AverageQuantity  int    `json:"average_quantity"`
	SuggestedPeople  int    `json:"suggested_people"`
	MemberMode       string `json:"member_mode"`
	Team             string `json:"team"`
	Stock            int    `json:"stock"`
	DueDate          string `json:"due_date"`
	RequiredStock    int    `json:"required_stock"`
	StockAvailable   bool   `json:"stock_available"`
	Eligible         bool   `json:"eligible"`
	PlannedDate      string `json:"planned_date"`
	PlannedQuantity  int    `json:"planned_quantity"`
	StockReserved    int    `json:"stock_reserved"`
	PlanStatus       string `json:"plan_status"`
}

func (a *App) planning(w http.ResponseWriter, r *http.Request) {
	today := time.Now()
	var cfgStart, cfgEnd, cfgRecessStart, cfgRecessEnd string
	var cfgTarget, cfgMonthly, cfgGideons, cfgAux, cfgSplit int
	_ = a.db.QueryRow("SELECT year_start,year_end,recess_start,recess_end,target_total,monthly_target,split_members,target_gideons,target_auxiliaries FROM settings WHERE id=1").Scan(&cfgStart, &cfgEnd, &cfgRecessStart, &cfgRecessEnd, &cfgTarget, &cfgMonthly, &cfgSplit, &cfgGideons, &cfgAux)
	if v := r.URL.Query().Get("today"); v != "" {
		if parsed, err := time.Parse("2006-01-02", v); err == nil {
			today = parsed
		}
	}
	fromDate, toDate := today, today.AddDate(0, 0, 40)
	if r.URL.Query().Get("from") == "" && cfgStart != "" {
		if parsed, err := time.Parse("2006-01-02", cfgStart); err == nil {
			fromDate = parsed
		}
	}
	if r.URL.Query().Get("to") == "" && cfgEnd != "" {
		if parsed, err := time.Parse("2006-01-02", cfgEnd); err == nil {
			toDate = parsed
		}
	}
	if v := r.URL.Query().Get("from"); v != "" {
		if parsed, err := time.Parse("2006-01-02", v); err == nil {
			fromDate = parsed
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		if parsed, err := time.Parse("2006-01-02", v); err == nil {
			toDate = parsed
		}
	}
	if toDate.Before(fromDate) {
		toDate = fromDate
	}
	if cfgTarget == 0 {
		cfgTarget = int(a.reportTarget())
	}
	stockFilter := r.URL.Query().Get("stock")
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	intervals := map[string]int{"escola": 1095, "hotel": 182, "militar": 365, "pris": 365, "clinica": 91, "hospital": 30, "asilo": 30, "escritorio": 365}
	var configuredRules map[string]int
	var rulesJSON string
	if a.db.QueryRow("SELECT rules_json FROM settings WHERE id=1").Scan(&rulesJSON) == nil && rulesJSON != "" {
		if json.Unmarshal([]byte(rulesJSON), &configuredRules) == nil {
			for key, days := range configuredRules {
				if days > 0 {
					intervals[strings.ToLower(key)] = days
				}
			}
		}
	}
	product := func(typ string) string {
		t := normalizeName(typ)
		switch {
		case strings.Contains(t, "escola"):
			return "Bolso Azul / Médio"
		case strings.Contains(t, "hotel"):
			return "Médio / Bolso Azul"
		case strings.Contains(t, "militar"), strings.Contains(t, "escritorio"), strings.Contains(t, "pres"):
			return "Bolso Azul"
		case strings.Contains(t, "hospital"), strings.Contains(t, "clinica"), strings.Contains(t, "asilo"):
			return "Bolso Branco"
		}
		return "A confirmar"
	}
	intervalFor := func(typ string) (int, string) {
		t := normalizeName(typ)
		for key, days := range intervals {
			if strings.Contains(t, key) {
				return days, map[int]string{1095: "A cada 3 anos", 182: "Semestral", 365: "Anual", 91: "Trimestral", 30: "Mensal"}[days]
			}
		}
		return 0, "Sem regra automática"
	}
	type hist struct {
		date time.Time
		qty  int
		turn string
	}
	history := map[string][]hist{}
	rs, _ := a.db.Query("SELECT name,date,status,quantity FROM records WHERE kind='distribuicoes'")
	if rs != nil {
		defer rs.Close()
		for rs.Next() {
			var name, date, turn string
			var qty int
			if rs.Scan(&name, &date, &turn, &qty) != nil {
				continue
			}
			d := parseDate(date)
			if !d.IsZero() {
				history[normalizeName(name)+"|"+normalizeName(turn)] = append(history[normalizeName(name)+"|"+normalizeName(turn)], hist{d, qty, turn})
			}
		}
	}
	visitHistory := map[string]time.Time{}
	vr, _ := a.db.Query("SELECT name,date FROM records WHERE kind='visitas'")
	if vr != nil {
		defer vr.Close()
		for vr.Next() {
			var name, date string
			if vr.Scan(&name, &date) != nil {
				continue
			}
			d := parseDate(date)
			key := normalizeName(name)
			if !d.IsZero() && (visitHistory[key].IsZero() || d.After(visitHistory[key])) {
				visitHistory[key] = d
			}
		}
	}
	stock := map[string]int{}
	stockStatus := map[string]string{}
	ss, _ := a.db.Query("SELECT exercise,name,stock_reported,stock_calculated,difference FROM records WHERE kind='estoque_detalhado' AND name<>'Total geral' ORDER BY exercise DESC,id DESC")
	if ss != nil {
		defer ss.Close()
		currentEx := ""
		for ss.Next() {
			var ex, name string
			var reported, calculated, diff int
			if ss.Scan(&ex, &name, &reported, &calculated, &diff) != nil {
				continue
			}
			if currentEx == "" {
				currentEx = ex
			} else if ex != currentEx {
				// Somente o exercício mais recente; o representante de cada bucket
				// é o produto com maior saldo informado (ex.: Médio (mesa) 1877 em
				// vez de Médio Trilingue 0), nunca o último por ordem de inserção.
				continue
			}
			p := stockProduct(name)
			if p == "" {
				continue
			}
			candidate := calculated
			if reported > 0 {
				candidate = reported
			}
			if candidate > stock[p] {
				stock[p] = candidate
				stockStatus[p] = map[bool]string{true: "revisar saldo", false: "saldo conferido"}[diff != 0]
			}
		}
	}
	out := []planningSlot{}
	locs, _ := a.db.Query("SELECT external_id,name,address,type FROM records WHERE kind='locais' AND lower(status) NOT IN ('inativo','não ativo','não ativa','inelegível') ORDER BY name")
	if locs != nil {
		defer locs.Close()
		for locs.Next() {
			var id, name, address, typ string
			if locs.Scan(&id, &name, &address, &typ) != nil {
				continue
			}
			days, rule := intervalFor(typ)
			if days == 0 {
				continue
			}
			keys := []string{}
			isSchool := strings.Contains(strings.ToLower(typ), "escola")
			if isSchool {
				for k := range history {
					if strings.HasPrefix(k, normalizeName(name)+"|") {
						keys = append(keys, k)
					}
				}
				if len(keys) == 0 {
					keys = []string{normalizeName(name) + "|"}
				}
			} else {
				for k := range history {
					if strings.HasPrefix(k, normalizeName(name)+"|") {
						keys = append(keys, k)
					}
				}
				if len(keys) == 0 {
					keys = []string{normalizeName(name) + "|"}
				}
				if len(keys) > 1 {
					merged := []hist{}
					for _, key := range keys {
						merged = append(merged, history[key]...)
					}
					history[normalizeName(name)+"|merged"] = merged
					keys = []string{normalizeName(name) + "|merged"}
				}
			}
			for _, key := range keys {
				hs := history[key]
				var last time.Time
				total, n := 0, 0
				turn := ""
				for _, h := range hs {
					if h.date.After(last) {
						last = h.date
					}
					if h.qty > 0 {
						total += h.qty
						n++
					}
					turn = h.turn
				}
				since := 0
				if !last.IsZero() {
					since = int(today.Sub(last).Hours() / 24)
				}
				avg := 0
				if n > 0 {
					avg = total / n
				}
				suggested := 1
				if avg > 0 {
					// 100 NTs/hora por pessoa durante 50 minutos = 83,33 NTs por distribuição.
					// A divisão inteira arredonda para cima para não subdimensionar a equipe.
					suggested = (avg*3 + 249) / 250
				}
				prod := product(typ)
				memberMode := "Gideões"
				lowerType := strings.ToLower(typ)
				if cfgSplit != 0 {
					switch {
					case strings.Contains(lowerType, "hospital"), strings.Contains(lowerType, "clínica"), strings.Contains(lowerType, "clinica"), strings.Contains(lowerType, "asilo"), strings.Contains(lowerType, "presídio"), strings.Contains(lowerType, "presidio"):
						memberMode = "Gideões + Auxiliares"
					case strings.Contains(lowerType, "escola"), strings.Contains(lowerType, "faculdade"), strings.Contains(lowerType, "universidade"):
						memberMode = "Gideões (Auxiliares sob solicitação)"
					}
				}
				st := stockStatus[stockKey(prod)]
				stockValue := stock[stockKey(prod)]
				if st == "" && stockValue == 0 {
					st = "sem saldo no snapshot"
				}
				due := today
				if !last.IsZero() {
					due = last.AddDate(0, 0, days)
				}
				required := avg
				if required == 0 {
					required = 80
				}
				stockAvailable := stockValue >= required
				eligible := !due.After(toDate)
				if stockFilter == "available" && (!eligible || !stockAvailable) {
					continue
				}
				if stockFilter == "shortage" && stockAvailable {
					continue
				}
				if stockFilter == "review" && !strings.Contains(st, "revisar") {
					continue
				}
				out = append(out, planningSlot{ID: id, Name: name, Address: address, Type: typ, Turn: turn, Rule: rule, LastDate: formatDate(last), DaysSince: since, IntervalDays: days, PreviousQuantity: total, AverageQuantity: avg, SuggestedPeople: suggested, MemberMode: memberMode, Product: prod, Stock: stockValue, StockStatus: st, DueDate: formatDate(due), RequiredStock: required, StockAvailable: stockAvailable, Eligible: eligible})
			}
		}
	}
	churches, _ := a.db.Query("SELECT external_id,name,address,type FROM records WHERE kind='igrejas' AND lower(status) NOT LIKE '%ineleg%'")
	if churches != nil {
		defer churches.Close()
		for churches.Next() {
			var id, name, address, typ string
			if churches.Scan(&id, &name, &address, &typ) != nil {
				continue
			}
			last := visitHistory[normalizeName(name)]
			since := 0
			if !last.IsZero() {
				since = int(today.Sub(last).Hours() / 24)
			}
			due := today
			if !last.IsZero() {
				due = last.AddDate(0, 0, 365)
			}
			eligible := !due.After(toDate)
			if stockFilter == "available" && !eligible {
				continue
			}
			if stockFilter == "shortage" || stockFilter == "review" {
				continue
			}
			memberMode := "Gideões"
			if cfgSplit != 0 {
				memberMode = "Gideões (visita à igreja)"
			}
			out = append(out, planningSlot{ID: id, Name: name, Address: address, Type: "Igrejas", Rule: "Anual (mesmo domingo/mês)", LastDate: formatDate(last), DaysSince: since, IntervalDays: 365, DueDate: formatDate(due), Product: "Visita à igreja", StockStatus: "não se aplica", SuggestedPeople: 2, MemberMode: memberMode, StockAvailable: true, Eligible: eligible})
		}
	}
	// Monta uma sugestão de plano: somente dias úteis, fora do recesso,
	// distribuindo o estoque por produto e priorizando locais já elegíveis.
	workdays := []time.Time{}
	for d := fromDate; !d.After(toDate); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		if cfgRecessStart != "" && cfgRecessEnd != "" {
			rs, re := parseDate(cfgRecessStart), parseDate(cfgRecessEnd)
			if !rs.IsZero() && !re.IsZero() && !d.Before(rs) && !d.After(re) {
				continue
			}
		}
		workdays = append(workdays, d)
	}
	reserved := map[string]int{}
	plannedTotal := 0
	var delivered int64
	planExercise := a.reportExercise()
	if planExercise != "" {
		_ = a.db.QueryRow("SELECT COALESCE(SUM(quantity),0) FROM records WHERE kind='distribuicoes' AND exercise=?", planExercise).Scan(&delivered)
	}
	monthlyUsed := map[string]int{}
	teamUsed := map[string]map[string]int{}
	dayIndex := 0
	for i := range out {
		item := &out[i]
		item.PlanStatus = "fora do plano"
		if !item.Eligible || item.Type == "Igrejas" || item.Product == "Visita à igreja" {
			continue
		}
		need := item.AverageQuantity
		if need <= 0 {
			need = 80
		}
		available := item.Stock - reserved[stockKey(item.Product)]
		if available < need {
			item.PlanStatus = "estoque insuficiente"
			continue
		}
		if cfgTarget > 0 && plannedTotal+need > cfgTarget-int(delivered) {
			need = cfgTarget - int(delivered) - plannedTotal
		}
		if need <= 0 || dayIndex >= len(workdays) {
			item.PlanStatus = "aguarda capacidade do período"
			continue
		}
		month := workdays[dayIndex].Format("2006-01")
		if _, ok := teamUsed[month]; !ok {
			teamUsed[month] = map[string]int{}
		}
		if cfgMonthly > 0 && monthlyUsed[month] >= cfgMonthly {
			for dayIndex < len(workdays) && workdays[dayIndex].Format("2006-01") == month {
				dayIndex++
			}
			if dayIndex >= len(workdays) {
				item.PlanStatus = "aguarda limite mensal"
				continue
			}
			month = workdays[dayIndex].Format("2006-01")
			if _, ok := teamUsed[month]; !ok {
				teamUsed[month] = map[string]int{}
			}
		}
		team := "Gideões"
		if cfgSplit != 0 {
			auxAllowed := auxiliaryAllowed(item.Type)
			auxQuota := cfgMonthly / 2
			gideonQuota := cfgMonthly - auxQuota
			if cfgMonthly == 0 {
				auxQuota, gideonQuota = 1, 1
			}
			if auxAllowed && teamUsed[month]["Auxiliares"] < auxQuota {
				team = "Auxiliares"
			} else if teamUsed[month]["Gideões"] >= gideonQuota {
				if auxAllowed && teamUsed[month]["Auxiliares"] < auxQuota {
					team = "Auxiliares"
				} else {
					item.PlanStatus = "aguarda equipe"
					continue
				}
			}
		}
		item.PlannedQuantity = need
		item.StockReserved = need
		item.PlannedDate = workdays[dayIndex].Format("02/01/2006")
		item.PlanStatus = "sugerido"
		item.Team = team
		item.MemberMode = team
		teamUsed[month][team]++
		monthlyUsed[month]++
		reserved[stockKey(item.Product)] += need
		plannedTotal += need
		dayIndex++
	}
	if q != "" {
		filtered := out[:0]
		for _, item := range out {
			haystack := strings.ToLower(item.Name + " " + item.Address + " " + item.Type)
			if strings.Contains(haystack, q) {
				filtered = append(filtered, item)
			}
		}
		out = filtered
	}
	writeJSON(w, map[string]any{"as_of": today.Format("2006-01-02"), "from": fromDate.Format("2006-01-02"), "to": toDate.Format("2006-01-02"), "recess_start": cfgRecessStart, "recess_end": cfgRecessEnd, "rules": intervals, "items": out, "target_total": cfgTarget, "delivered_total": delivered, "remaining_total": maxInt64(int64(cfgTarget)-delivered, 0), "planned_total": plannedTotal, "monthly_target": cfgMonthly, "split_members": cfgSplit != 0, "target_gideons": cfgGideons, "target_auxiliaries": cfgAux})
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (a *App) reportTarget() int64 {
	exercise := a.reportExercise()
	if exercise == "" {
		return 0
	}
	var target int64
	_ = a.db.QueryRow("SELECT COALESCE(SUM(stock_target),0) FROM records WHERE kind='estoque_detalhado' AND name<>'Total geral' AND exercise=?", exercise).Scan(&target)
	return target
}

func (a *App) reportExercise() string {
	var exercise string
	_ = a.db.QueryRow("SELECT exercise FROM records WHERE kind='estoque_detalhado' AND name<>'Total geral' AND stock_target>0 ORDER BY exercise DESC LIMIT 1").Scan(&exercise)
	return exercise
}
func parseDate(s string) time.Time {
	for _, layout := range []string{"2006-01-02", "02/01/2006", "02-01-2006"} {
		if d, e := time.Parse(layout, strings.TrimSpace(s)); e == nil {
			return d
		}
	}
	return time.Time{}
}
func formatDate(d time.Time) string {
	if d.IsZero() {
		return ""
	}
	return d.Format("02/01/2006")
}
func stockProduct(s string) string {
	t := normalizeName(s)
	switch {
	case strings.Contains(t, "bolso branco"):
		return "Bolso Branco"
	case strings.Contains(t, "bolso azul"):
		return "Bolso Azul"
	case strings.Contains(t, "medio"):
		return "Medio"
	}
	return ""
}
func stockKey(s string) string {
	first := strings.SplitN(s, "/", 2)[0]
	t := normalizeName(first)
	switch {
	case strings.Contains(t, "branco"):
		return "Bolso Branco"
	case strings.Contains(t, "azul"):
		return "Bolso Azul"
	case strings.Contains(t, "medio"):
		return "Medio"
	}
	return ""
}
func first(m map[string]any, ks ...string) string {
	for _, k := range ks {
		if x, ok := m[k]; ok {
			return fmt.Sprint(x)
		}
	}
	return ""
}
func number(m map[string]any, k string) int { n, _ := strconv.Atoi(first(m, k)); return n }
func numberFloat(m map[string]any, k string) float64 {
	n, _ := strconv.ParseFloat(first(m, k), 64)
	return n
}
func text(a []any, i int) string {
	if i >= len(a) || a[i] == nil {
		return ""
	}
	return html.UnescapeString(fmt.Sprint(a[i]))
}
func joinParts(parts ...string) string {
	clean := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			clean = append(clean, p)
		}
	}
	return strings.Join(clean, ", ")
}
func isHeaderRow(row []any) bool {
	return len(row) > 4 && (strings.EqualFold(text(row, 0), "Data") || strings.EqualFold(text(row, 0), "Data Distr.") || (strings.EqualFold(text(row, 2), "Tipo") && strings.EqualFold(text(row, 4), "Nome")))
}
func quantityFrom(s string) int {
	re := regexp.MustCompile(`(?i)(?:azul|branco|mesa|total|trilingue|bilingue|pessoal)[^0-9]*([0-9]+)`)
	n := 0
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		x, _ := strconv.Atoi(m[1])
		n += x
	}
	return n
}
func exerciseFrom(s string) string {
	re := regexp.MustCompile(`(20[2-3][0-9])`)
	m := re.FindStringSubmatch(s)
	if len(m) > 1 {
		n, _ := strconv.Atoi(m[1])
		return fmt.Sprintf("%d/%d", n, n+1)
	}
	return ""
}
func (a *App) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	t, _ := template.ParseFS(webFS, "web/index.html")
	_ = t.Execute(w, nil)
}
func (a *App) staticAsset(path, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, err := webFS.ReadFile(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Write(b)
	}
}
func (a *App) summary(w http.ResponseWriter, r *http.Request) {
	rows, _ := a.db.Query("SELECT kind,COUNT(*) FROM records GROUP BY kind")
	defer rows.Close()
	c := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		rows.Scan(&k, &n)
		c[k] = n
	}
	if c["estoque_detalhado"] > 0 {
		c["inconsistencias"] = c["estoque_detalhado"]
		delete(c, "estoque_detalhado")
	}
	var exercises []string
	erows, _ := a.db.Query("SELECT DISTINCT exercise FROM records WHERE exercise <> '' ORDER BY exercise")
	defer erows.Close()
	for erows.Next() {
		var exercise string
		if erows.Scan(&exercise) == nil {
			exercises = append(exercises, exercise)
		}
	}
	types := []map[string]any{}
	trows, _ := a.db.Query("SELECT type, COUNT(*), COALESCE(SUM(quantity),0) FROM records WHERE kind='distribuicoes' GROUP BY type ORDER BY SUM(quantity) DESC")
	defer trows.Close()
	for trows.Next() {
		var typ string
		var count, volume int64
		if trows.Scan(&typ, &count, &volume) == nil {
			types = append(types, map[string]any{"type": typ, "count": count, "volume": volume})
		}
	}
	writeJSON(w, map[string]any{"counts": c, "exercises": exercises, "distribution_types": types})
}

func (a *App) types(w http.ResponseWriter, r *http.Request) {
	k := r.URL.Query().Get("kind")
	if k == "inconsistencias" {
		k = "estoque_detalhado"
	}
	if k == "" {
		http.Error(w, "kind obrigatório", 400)
		return
	}
	rows, err := a.db.Query("SELECT DISTINCT type FROM records WHERE kind=? AND trim(type)<>'' ORDER BY type", k)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var typ string
		if rows.Scan(&typ) == nil {
			out = append(out, typ)
		}
	}
	writeJSON(w, map[string]any{"types": out})
}

func (a *App) config(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		var field, yearStart, yearEnd, recessStart, recessEnd, rules string
		var target, monthly, split, gideons, auxiliaries, configured int
		err := a.db.QueryRow("SELECT field,year_start,year_end,recess_start,recess_end,target_total,monthly_target,split_members,target_gideons,target_auxiliaries,rules_json,configured FROM settings WHERE id=1").Scan(&field, &yearStart, &yearEnd, &recessStart, &recessEnd, &target, &monthly, &split, &gideons, &auxiliaries, &rules, &configured)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		if target == 0 {
			target = int(a.reportTarget())
		}
		writeJSON(w, map[string]any{"field": field, "year_start": yearStart, "year_end": yearEnd, "recess_start": recessStart, "recess_end": recessEnd, "target_total": target, "report_target": a.reportTarget(), "report_exercise": a.reportExercise(), "monthly_target": monthly, "split_members": split != 0, "target_gideons": gideons, "target_auxiliaries": auxiliaries, "rules_json": rules, "configured": configured != 0})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "somente GET ou POST", 405)
		return
	}
	var in struct {
		Field, YearStart, YearEnd, RecessStart, RecessEnd, RulesJSON string
		TargetTotal, MonthlyTarget, TargetGideons, TargetAuxiliaries int
		SplitMembers                                                 bool
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Field) == "" || in.YearStart == "" || in.YearEnd == "" {
		http.Error(w, "campo e período do ano gideônico são obrigatórios", 400)
		return
	}
	if in.RulesJSON == "" {
		in.RulesJSON = "{}"
	}
	_, err := a.db.Exec("UPDATE settings SET field=?,year_start=?,year_end=?,recess_start=?,recess_end=?,target_total=?,monthly_target=?,split_members=?,target_gideons=?,target_auxiliaries=?,rules_json=?,configured=1 WHERE id=1", strings.TrimSpace(in.Field), in.YearStart, in.YearEnd, in.RecessStart, in.RecessEnd, in.TargetTotal, in.MonthlyTarget, boolInt(in.SplitMembers), in.TargetGideons, in.TargetAuxiliaries, in.RulesJSON)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "message": "Configuração do planejamento salva"})
}

func (a *App) plans(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := a.db.Query("SELECT plan_key,plan_date,local_id,local_name,type,turn,quantity,member_mode,status,note FROM plans ORDER BY plan_date,local_name")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var key, date, id, name, typ, turn, mode, status, note string
			var qty int
			if rows.Scan(&key, &date, &id, &name, &typ, &turn, &qty, &mode, &status, &note) == nil {
				out = append(out, map[string]any{"plan_key": key, "plan_date": date, "local_id": id, "local_name": name, "type": typ, "turn": turn, "quantity": qty, "member_mode": mode, "status": status, "note": note})
			}
		}
		writeJSON(w, out)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "somente GET ou POST", 405)
		return
	}
	var in []struct {
		PlanKey, PlanDate, LocalID, LocalName, Type, Turn, MemberMode, Status, Note string
		Quantity                                                                    int
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "plano inválido", 400)
		return
	}
	tx, err := a.db.Begin()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if _, err = tx.Exec("DELETE FROM plans"); err != nil {
		_ = tx.Rollback()
		http.Error(w, err.Error(), 500)
		return
	}
	for _, p := range in {
		if p.Quantity <= 0 || p.PlanDate == "" {
			continue
		}
		if _, err = tx.Exec("INSERT INTO plans(plan_key,plan_date,local_id,local_name,type,turn,quantity,member_mode,status,note) VALUES(?,?,?,?,?,?,?,?,?,?)", p.PlanKey, p.PlanDate, p.LocalID, p.LocalName, p.Type, p.Turn, p.Quantity, p.MemberMode, p.Status, p.Note); err != nil {
			_ = tx.Rollback()
			http.Error(w, err.Error(), 500)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "saved": len(in)})
}

func (a *App) plansPDF(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query("SELECT plan_date,local_name,type,turn,quantity,member_mode FROM plans WHERE quantity>0 ORDER BY plan_date,local_name")
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()
	lines := []string{"GIDEOES DASHBOARD - PLANO DE DISTRIBUICOES", "Gerado em " + time.Now().Format("02/01/2006 15:04"), "Data       Local                         Tipo             Turno     NTs  Equipe"}
	for rows.Next() {
		var date, name, typ, turn, mode string
		var qty int
		if rows.Scan(&date, &name, &typ, &turn, &qty, &mode) == nil {
			lines = append(lines, fmt.Sprintf("%-10s %-28s %-16s %-9s %4d  %s", date, clipPDF(name, 28), clipPDF(typ, 16), clipPDF(turn, 9), qty, clipPDF(mode, 18)))
		}
	}
	if len(lines) == 3 {
		lines = append(lines, "Nenhum item salvo no plano.")
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", "attachment; filename=plano-distribuicoes.pdf")
	_, _ = w.Write(simplePDF(lines))
}

func simplePDF(lines []string) []byte {
	const perPage = 45
	pages := [][]string{}
	for i := 0; i < len(lines); i += perPage {
		end := i + perPage
		if end > len(lines) {
			end = len(lines)
		}
		pages = append(pages, lines[i:end])
	}
	if len(pages) == 0 {
		pages = append(pages, []string{"Plano vazio"})
	}
	fontID := 3 + len(pages)*2
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", ""}
	kids := ""
	for i := range pages {
		pageID := 3 + i*2
		kids += fmt.Sprintf("%d 0 R ", pageID)
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", kids, len(pages))
	for i, page := range pages {
		pageID := 3 + i*2
		contentID := pageID + 1
		var content strings.Builder
		content.WriteString("BT /F1 8 Tf 32 805 Td 11 TL\n")
		for _, line := range page {
			content.WriteString("(")
			content.WriteString(pdfASCII(line))
			content.WriteString(") Tj T*\n")
		}
		content.WriteString("ET")
		objects = append(objects, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>", fontID, contentID), fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content.String()), content.String()))
	}
	objects = append(objects, "<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>")
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := []int{0}
	for i, obj := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, off := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF", len(objects)+1, xref)
	return out.Bytes()
}

func pdfASCII(s string) string {
	return strings.NewReplacer("á", "a", "à", "a", "ã", "a", "â", "a", "é", "e", "ê", "e", "í", "i", "ó", "o", "ô", "o", "õ", "o", "ú", "u", "ç", "c", "Á", "A", "É", "E", "Í", "I", "Ó", "O", "Ú", "U", "Ç", "C", "\\", "\\\\", "(", "\\(", ")", "\\)").Replace(s)
}

func clipPDF(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
func (a *App) records(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	k := r.URL.Query().Get("kind")
	ex := r.URL.Query().Get("exercise")
	statusFilter := r.URL.Query().Get("status")
	typeFilter := r.URL.Query().Get("type")
	sortField := r.URL.Query().Get("sort")
	sortDir := strings.ToLower(r.URL.Query().Get("dir"))
	where := []string{"1=1"}
	args := []any{}
	if k != "" {
		if k == "inconsistencias" {
			where = append(where, "kind='estoque_detalhado'", "name<>'Total geral'")
		} else {
			where = append(where, "kind=?")
			args = append(args, k)
		}
	}
	if ex != "" {
		where = append(where, "exercise=?")
		args = append(args, ex)
	}
	if statusFilter == "active" {
		where = append(where, "trim(status)<>''", "lower(status) NOT LIKE '%inativ%'", "lower(status) NOT LIKE '%ineleg%'", "lower(status) NOT LIKE '%sem cadastro%'")
	}
	if statusFilter == "inactive" {
		where = append(where, "(lower(status) LIKE '%inativ%' OR lower(status) LIKE '%ineleg%' OR lower(status) LIKE '%sem cadastro%')")
	}
	if typeFilter != "" {
		where = append(where, "type=?")
		args = append(args, typeFilter)
	}
	if q != "" {
		where = append(where, "(lower(name) LIKE lower(?) OR lower(address) LIKE lower(?) OR lower(raw) LIKE lower(?))")
		x := "%" + q + "%"
		args = append(args, x, x, x)
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	if pageSize < 1 || pageSize > 200 {
		pageSize = 25
	}
	var total int
	filterArgs := append([]any(nil), args...)
	if err := a.db.QueryRow("SELECT COUNT(*) FROM records WHERE "+strings.Join(where, " AND "), filterArgs...).Scan(&total); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	orderBy := "id"
	switch sortField {
	case "external_id":
		orderBy = "external_id"
	case "exercise":
		orderBy = "exercise"
	case "name":
		orderBy = "name"
	case "address":
		orderBy = "address"
	case "line":
		orderBy = "line"
	case "type":
		orderBy = "type"
	case "status":
		orderBy = "status"
	case "date":
		orderBy = "CASE WHEN date GLOB '[0-9][0-9]/[0-9][0-9]/[0-9][0-9][0-9][0-9]' THEN substr(date,7,4)||substr(date,4,2)||substr(date,1,2) WHEN date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]' THEN substr(date,1,4)||substr(date,6,2)||substr(date,9,2) ELSE date END"
	case "quantity":
		orderBy = "quantity"
	case "similarity":
		orderBy = "similarity"
	case "difference":
		orderBy = "difference"
	case "previous":
		orderBy = "stock_previous"
	case "received":
		orderBy = "stock_received"
	case "distributed":
		orderBy = "stock_distributed"
	case "calculated":
		orderBy = "stock_calculated"
	case "reported":
		orderBy = "stock_reported"
	case "target":
		orderBy = "stock_target"
	case "realized":
		orderBy = "stock_realized"
	case "sent":
		orderBy = "stock_sent"
	case "transfers":
		orderBy = "stock_transfers"
	}
	if sortDir != "asc" {
		sortDir = "desc"
	}
	var quantityTotal int64
	if k == "distribuicoes" {
		_ = a.db.QueryRow("SELECT COALESCE(SUM(quantity),0) FROM records WHERE "+strings.Join(where, " AND "), filterArgs...).Scan(&quantityTotal)
	}
	args = append(args, pageSize, (page-1)*pageSize)
	rs, e := a.db.Query("SELECT id,COALESCE(external_id,''),COALESCE(exercise,''),COALESCE(name,''),COALESCE(address,''),COALESCE(type,''),COALESCE(status,''),COALESCE(date,''),quantity,similarity,difference,COALESCE(line,''),table_num,stock_previous,stock_received,stock_distributed,stock_reported,stock_calculated,stock_target,stock_realized,stock_sent,stock_transfers,stock_value FROM records WHERE "+strings.Join(where, " AND ")+" ORDER BY "+orderBy+" "+sortDir+", id DESC LIMIT ? OFFSET ?", args...)
	if e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	defer rs.Close()
	out := []map[string]any{}
	for rs.Next() {
		var id, qty, diff, tableNum, previous, received, distributed, reported, calculated, target, realized, sent, transfers int64
		var stockValue float64
		var externalID, ex, name, address, typ, status, date string
		var line string
		var sim float64
		if err := rs.Scan(&id, &externalID, &ex, &name, &address, &typ, &status, &date, &qty, &sim, &diff, &line, &tableNum, &previous, &received, &distributed, &reported, &calculated, &target, &realized, &sent, &transfers, &stockValue); err != nil {
			continue
		}
		out = append(out, map[string]any{"id": id, "external_id": externalID, "exercise": ex, "name": name, "address": address, "type": typ, "status": status, "date": date, "quantity": qty, "similarity": sim, "difference": diff, "line": line, "table": tableNum, "previous": previous, "received": received, "distributed": distributed, "reported": reported, "calculated": calculated, "target": target, "realized": realized, "sent": sent, "transfers": transfers, "stock_value": stockValue})
	}
	if k == "sem_distribuicao" {
		a.enrichSemDistribution(out)
	}
	if k == "inconsistencias" {
		distByExercise := map[string]int64{}
		reportedRealizedByExercise := map[string]int64{}
		ordersSentByExercise := map[string]int64{}
		ordersPendingByExercise := map[string]int64{}
		if rows, err := a.db.Query("SELECT exercise,COALESCE(SUM(quantity),0) FROM records WHERE kind='distribuicoes' GROUP BY exercise"); err == nil {
			defer rows.Close()
			for rows.Next() {
				var ex string
				var total int64
				if rows.Scan(&ex, &total) == nil {
					distByExercise[ex] = total
				}
			}
		}
		if rows, err := a.db.Query("SELECT exercise,COALESCE(SUM(stock_realized),0) FROM records WHERE kind='estoque_detalhado' AND name<>'Total geral' GROUP BY exercise"); err == nil {
			defer rows.Close()
			for rows.Next() {
				var ex string
				var total int64
				if rows.Scan(&ex, &total) == nil {
					reportedRealizedByExercise[ex] = total
				}
			}
		}
		if rows, err := a.db.Query("SELECT exercise,COALESCE(SUM(quantity),0) FROM records WHERE kind='pedidos' AND lower(status) IN ('enviado','recebido','recebida','concluido','concluído') GROUP BY exercise"); err == nil {
			defer rows.Close()
			for rows.Next() {
				var ex string
				var total int64
				if rows.Scan(&ex, &total) == nil {
					ordersSentByExercise[ex] = total
				}
			}
		}
		if rows, err := a.db.Query("SELECT exercise,COALESCE(SUM(quantity),0) FROM records WHERE kind='pedidos' AND lower(status) NOT IN ('enviado','recebido','recebida','concluido','concluído') GROUP BY exercise"); err == nil {
			defer rows.Close()
			for rows.Next() {
				var ex string
				var total int64
				if rows.Scan(&ex, &total) == nil {
					ordersPendingByExercise[ex] = total
				}
			}
		}
		for _, item := range out {
			ex, _ := item["exercise"].(string)
			distributions := distByExercise[ex]
			reportedRealized := reportedRealizedByExercise[ex]
			pending := ordersPendingByExercise[ex]
			item["distribution_total_exercise"] = distributions
			item["reported_realized_total_exercise"] = reportedRealized
			item["distribution_delta_exercise"] = distributions - reportedRealized
			item["orders_sent_total_exercise"] = ordersSentByExercise[ex]
			item["orders_pending_total_exercise"] = pending
			item["projected_balance_after_pending_orders"] = item["reported"].(int64) + pending
			item["reconciliation_status"] = reconciliationStatus(distributions, reportedRealized, ordersSentByExercise[ex], pending)
			item["reconciliation_basis"] = "distribuições + pedidos + relatório detalhado"
		}
	}
	writeJSON(w, map[string]any{"items": out, "total": total, "quantity_total": quantityTotal, "page": page, "page_size": pageSize, "pages": (total + pageSize - 1) / pageSize})
}

func reconciliationStatus(distributed, realized, sent, pending int64) string {
	if distributed == 0 && realized == 0 && sent == 0 && pending == 0 {
		return "sem movimentação"
	}
	if distributed == realized && pending == 0 {
		return "conciliado"
	}
	return "inconsistência para revisão"
}

func auxiliaryAllowed(typ string) bool {
	t := normalizeName(typ)
	return strings.Contains(t, "hospital") || strings.Contains(t, "clinica") || strings.Contains(t, "asilo") || strings.Contains(t, "pres") || strings.Contains(t, "escola") || strings.Contains(t, "universidade") || strings.Contains(t, "faculdade")
}

func (a *App) enrichSemDistribution(out []map[string]any) {
	rows, _ := a.db.Query("SELECT external_id,name,address FROM records WHERE kind='locais'")
	defer rows.Close()
	type loc struct{ id, name, address string }
	var locals []loc
	for rows.Next() {
		var x loc
		if rows.Scan(&x.id, &x.name, &x.address) == nil {
			locals = append(locals, x)
		}
	}
	dr, _ := a.db.Query("SELECT name,quantity FROM records WHERE kind='distribuicoes'")
	defer dr.Close()
	totals := map[string]int64{}
	for dr.Next() {
		var n string
		var q int64
		if dr.Scan(&n, &q) == nil {
			totals[normalizeName(n)] += q
		}
	}
	for _, item := range out {
		name := fmt.Sprint(item["name"])
		best := loc{}
		score := 0.0
		for _, x := range locals {
			if x.id == fmt.Sprint(item["external_id"]) {
				continue
			}
			s := nameSimilarity(name, x.name)
			if s > score {
				score = s
				best = x
			}
		}
		if score >= 0.75 {
			item["match_id"] = best.id
			item["match_name"] = best.name
			item["match_address"] = best.address
			item["match_similarity"] = score * 100
			item["match_distribution_total"] = totals[normalizeName(best.name)]
		}
	}
}
func nameSimilarity(a, b string) float64 {
	aa := strings.Fields(normalizeName(a))
	bb := strings.Fields(normalizeName(b))
	if len(aa) == 0 || len(bb) == 0 {
		return 0
	}
	m := 0
	for _, x := range aa {
		for _, y := range bb {
			if x == y {
				m++
				break
			}
		}
	}
	den := len(aa)
	if len(bb) > den {
		den = len(bb)
	}
	return float64(m) / float64(den)
}

func (a *App) place(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		http.Error(w, "nome obrigatório", 400)
		return
	}
	rows, err := a.db.Query("SELECT exercise,date,name,address,type,quantity FROM records WHERE kind='distribuicoes' AND lower(name)=lower(?) ORDER BY date", name)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	total := 0
	for rows.Next() {
		var ex, date, n, address, typ string
		var qty int64
		if rows.Scan(&ex, &date, &n, &address, &typ, &qty) != nil {
			continue
		}
		total += int(qty)
		items = append(items, map[string]any{"exercise": ex, "date": date, "name": n, "address": address, "type": typ, "quantity": qty})
	}
	writeJSON(w, map[string]any{"name": name, "total_quantity": total, "items": items})
}
func (a *App) similar(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		http.Error(w, "nome obrigatório", 400)
		return
	}
	rows, err := a.db.Query("SELECT raw FROM records WHERE kind='duplicados'")
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	var pairs []map[string]any
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) == nil {
			pairs = append(pairs, m)
		}
	}
	rows.Close()

	selected := normalizeName(name)
	component := map[string]bool{selected: true}
	// A duplicate can be split across multiple pair rows. Close the
	// component transitively so one click shows every related ID.
	changed := true
	for changed {
		changed = false
		for _, m := range pairs {
			a, b := normalizeName(first(m, "item1_nome")), normalizeName(first(m, "item2_nome"))
			if component[a] || component[b] {
				if a != "" && !component[a] {
					component[a], changed = true, true
				}
				if b != "" && !component[b] {
					component[b], changed = true, true
				}
			}
		}
	}

	seen := map[string]bool{}
	out := []map[string]any{}
	for _, m := range pairs {
		for _, prefix := range []string{"item1", "item2"} {
			n := first(m, prefix+"_nome")
			id := first(m, prefix+"_id")
			seenKey := id
			if seenKey == "" {
				seenKey = normalizeName(n)
			}
			if n == "" || !component[normalizeName(n)] || seen[seenKey] {
				continue
			}
			seen[seenKey] = true
			historyRows, queryErr := a.db.Query("SELECT exercise,date,name,address,type,quantity FROM records WHERE kind='distribuicoes' AND lower(name)=lower(?) ORDER BY date", n)
			history := []map[string]any{}
			var total int64
			if queryErr == nil {
				for historyRows.Next() {
					var ex, date, historyName, address, typ string
					var qty int64
					if historyRows.Scan(&ex, &date, &historyName, &address, &typ, &qty) == nil {
						total += qty
						history = append(history, map[string]any{"exercise": ex, "date": date, "name": historyName, "address": address, "type": typ, "quantity": qty})
					}
				}
				historyRows.Close()
			}
			core := numberFloat(m, "similaridade_core")
			addressSimilarity := numberFloat(m, "similaridade_endereco")
			nameSimilarity := numberFloat(m, "similaridade_nome")
			out = append(out, map[string]any{"id": id, "name": n, "address": first(m, prefix+"_endereco"), "similarity": core, "name_similarity": nameSimilarity, "address_similarity": addressSimilarity, "address_review": addressSimilarity < 85, "distribution_total": total, "total_quantity": total, "history": history})
		}
	}
	writeJSON(w, map[string]any{"name": name, "items": out, "related_count": len(out)})
}
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

type duplicateRow struct {
	Name, Key string
	Items     []duplicateItem
}
type duplicateItem struct{ ID, Type, Address, Status string }

func (a *App) duplicatesExact(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query("SELECT external_id,name,type,address,status FROM records WHERE kind='locais' AND trim(name)<>'' ORDER BY name,external_id")
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()
	groups := map[string]*duplicateRow{}
	for rows.Next() {
		var id, name, typ, address, status string
		if rows.Scan(&id, &name, &typ, &address, &status) != nil {
			continue
		}
		key := normalizeName(name)
		if key == "" {
			continue
		}
		if groups[key] == nil {
			groups[key] = &duplicateRow{Name: name, Key: key}
		}
		groups[key].Items = append(groups[key].Items, duplicateItem{id, typ, address, status})
	}
	out := []duplicateRow{}
	for _, g := range groups {
		if len(g.Items) > 1 {
			out = append(out, *g)
		}
	}
	writeJSON(w, out)
}

func normalizeName(s string) string {
	s = strings.ToLower(html.UnescapeString(s))
	s = strings.NewReplacer("á", "a", "à", "a", "ã", "a", "â", "a", "ä", "a", "é", "e", "ê", "e", "ë", "e", "í", "i", "î", "i", "ï", "i", "ó", "o", "õ", "o", "ô", "o", "ö", "o", "ú", "u", "ü", "u", "ç", "c").Replace(s)
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(s, " ")
	return strings.TrimSpace(strings.Join(strings.Fields(s), " "))
}

func (a *App) duplicatesXLSX(w http.ResponseWriter, r *http.Request) {
	var groups []duplicateRow
	rows, err := a.db.Query("SELECT external_id,name,type,address,status FROM records WHERE kind='locais' AND trim(name)<>'' ORDER BY name,external_id")
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()
	groupsMap := map[string]*duplicateRow{}
	for rows.Next() {
		var id, name, typ, address, status string
		if rows.Scan(&id, &name, &typ, &address, &status) != nil {
			continue
		}
		key := normalizeName(name)
		if groupsMap[key] == nil {
			groupsMap[key] = &duplicateRow{Name: name, Key: key}
		}
		groupsMap[key].Items = append(groupsMap[key].Items, duplicateItem{id, typ, address, status})
	}
	for _, g := range groupsMap {
		if len(g.Items) > 1 {
			groups = append(groups, *g)
		}
	}
	data, err := makeXLSX(groups)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", "attachment; filename=duplicidades_nomes_exatos.xlsx")
	w.Write(data)
}
func makeXLSX(groups []duplicateRow) ([]byte, error) {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	files := map[string]string{"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`, `_rels/.rels`: `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`, `xl/workbook.xml`: `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Duplicidades" sheetId="1" r:id="rId1"/></sheets></workbook>`, `xl/_rels/workbook.xml.rels`: `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`}
	for n, c := range files {
		f, e := z.Create(n)
		if e != nil {
			return nil, e
		}
		f.Write([]byte(c))
	}
	f, e := z.Create("xl/worksheets/sheet1.xml")
	if e != nil {
		return nil, e
	}
	f.Write([]byte(`<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`))
	row := 1
	writeRow := func(vals ...string) {
		fmt.Fprintf(f, "<row r=\"%d\">", row)
		for i, v := range vals {
			fmt.Fprintf(f, "<c r=\"%s%d\" t=\"inlineStr\"><is><t>%s</t></is></c>", string(rune('A'+i)), row, xmlEscape(v))
		}
		fmt.Fprint(f, "</row>")
		row++
	}
	writeRow("Nome normalizado", "Nome do local", "ID", "Tipo", "Endereço", "Status")
	for _, g := range groups {
		for _, i := range g.Items {
			writeRow(g.Key, g.Name, i.ID, i.Type, i.Address, i.Status)
		}
	}
	f.Write([]byte(`</sheetData></worksheet>`))
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
func xmlEscape(s string) string { return html.EscapeString(s) }
func (a *App) extract(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "somente POST", 405)
		return
	}
	var in struct {
		User, Password, Field string
		From, To              int
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.User == "" || in.Password == "" {
		http.Error(w, "usuário e senha são obrigatórios", 400)
		return
	}
	if in.Field == "" {
		in.Field = "859"
	}
	if in.From < 2020 {
		in.From = 2020
	}
	if in.To < in.From || in.To > 2100 {
		in.To = in.From
	}
	targetDir := filepath.Join(filepath.Dir(a.dataDir), "campo_"+regexp.MustCompile(`[^0-9A-Za-z_-]`).ReplaceAllString(in.Field, "_"))
	if e := os.MkdirAll(targetDir, 0700); e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	if e := extractRemote(targetDir, in.User, in.Password, in.Field, in.From, in.To); e != nil {
		http.Error(w, e.Error(), 502)
		return
	}
	a.dataDir = targetDir
	if e := a.importLocal(true); e != nil {
		http.Error(w, e.Error(), 500)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "message": "Extração e importação concluídas em modo somente leitura"})
}
func extractRemote(dir, user, password, field string, from, to int) error {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 45 * time.Second, Jar: jar}
	get := func(u string) ([]byte, error) {
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", "AuditoriaGo/1.0")
		res, e := client.Do(req)
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		return io.ReadAll(res.Body)
	}
	post := func(u string, values url.Values) ([]byte, error) {
		req, _ := http.NewRequest("POST", u, strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", "AuditoriaGo/1.0")
		res, e := client.Do(req)
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		return io.ReadAll(res.Body)
	}
	login := "https://online.gideoes.org.br/sitenew/public/login"
	page, e := get(login)
	if e != nil {
		return e
	}
	tok := regexp.MustCompile(`name="_token" value="([^"]+)"`).FindSubmatch(page)
	if len(tok) < 2 {
		return fmt.Errorf("token de login não encontrado")
	}
	f := url.Values{"_token": {string(tok[1])}, "cpf": {user}, "password": {password}}
	req, _ := http.NewRequest("POST", login, strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, e := client.Do(req)
	if e != nil {
		return e
	}
	res.Body.Close()
	if res.StatusCode >= 400 {
		return fmt.Errorf("login rejeitado: HTTP %d", res.StatusCode)
	}
	for y := from; y <= to; y++ {
		u := fmt.Sprintf("https://online.gideoes.org.br/sitenew/public/escrituras/distribuicao/resultado?campo=%s&ano_ini=%d&tipo=0", url.QueryEscape(field), y)
		b, e := get(u)
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(dir, fmt.Sprintf("distribuicoes_%d.json", y)), normalizeRemoteTable(b), 0600); e != nil {
			return e
		}
		detail, e := post("https://online.gideoes.org.br/sitenew/public/escrituras/detalhadoescrituras/resultado", url.Values{"_token": {string(tok[1])}, "campo": {field}, "ano_ini": {strconv.Itoa(y)}})
		if e != nil {
			return e
		}
		if bytes.Contains(detail, []byte("Erro 404")) {
			return fmt.Errorf("relatório detalhado de escrituras %d retornou erro 404", y)
		}
		if e = os.WriteFile(filepath.Join(dir, fmt.Sprintf("relatorio_detalhado_escrituras_%d.html", y)), detail, 0600); e != nil {
			return e
		}
		orders, e := get(fmt.Sprintf("https://online.gideoes.org.br/sitenew/public/escrituras/pedidolist/resultado?campo=%s&ano_ini=%d", url.QueryEscape(field), y))
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(dir, fmt.Sprintf("pedidos_escrituras_%d.json", y)), normalizeRemoteTable(orders), 0600); e != nil {
			return e
		}
		vis, e := get(fmt.Sprintf("https://online.gideoes.org.br/sitenew/public/igrejas/detalhado-de-visitas-as-igrejas/resultado?campo=%s&ano_ini=%d", url.QueryEscape(field), y))
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(dir, fmt.Sprintf("visitas_igrejas_detalhado_%d.json", y)), normalizeRemoteTable(vis), 0600); e != nil {
			return e
		}
	}
	for _, typ := range []string{"4", "all"} {
		for _, status := range []struct{ value, suffix string }{{"1", "ativos"}, {"0", "inativos"}} {
			b, e := get(fmt.Sprintf("https://online.gideoes.org.br/sitenew/public/escrituras/locais/resultado?campo=%s&idtipoinst=%s&ativo=%s", url.QueryEscape(field), typ, status.value))
			if e != nil {
				return e
			}
			name := "locais_master.json"
			if typ == "4" {
				name = "locais_escolas_" + status.suffix + ".json"
			} else if status.value == "0" {
				name = "locais_inativos.json"
			}
			if e = os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
				return e
			}
		}
	}
	for _, item := range []struct{ endpoint, name string }{
		{fmt.Sprintf("escrituras/locaissemdistr/resultado?campo=%s&idtipoinst=all", url.QueryEscape(field)), "locais_sem_distribuicao_extraidos.json"},
		{fmt.Sprintf("igrejas/igrejas-sem-apresentacao/resultado?campo=%s", url.QueryEscape(field)), "igrejas_sem_apresentacao_extraidas.json"},
	} {
		b, e := get("https://online.gideoes.org.br/sitenew/public/" + item.endpoint)
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(dir, item.name), normalizeRemoteTable(b), 0600); e != nil {
			return e
		}
	}
	for y := from; y <= to; y++ {
		item := struct{ endpoint, name string }{fmt.Sprintf("igrejas/igrejas-a-visitar/resultado?campo=%s&ano_ini=%d", url.QueryEscape(field), y), fmt.Sprintf("igrejas_a_visitar_%d.json", y)}
		b, e := get("https://online.gideoes.org.br/sitenew/public/" + item.endpoint)
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(dir, item.name), normalizeRemoteTable(b), 0600); e != nil {
			return e
		}
	}
	churches, e := get(fmt.Sprintf("https://online.gideoes.org.br/sitenew/public/igrejas/cadastro/resultado?campo=%s&status=", url.QueryEscape(field)))
	if e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(dir, "igrejas_extraidas.html"), churches, 0600); e != nil {
		return e
	}
	return nil
}
func normalizeRemoteTable(b []byte) []byte {
	s := strings.TrimSpace(string(b))
	if strings.HasPrefix(s, "[") {
		return b
	}
	tr := regexp.MustCompile(`(?s)<tr[^>]*>(.*?)</tr>`)
	cell := regexp.MustCompile(`(?s)<t[dh][^>]*>(.*?)</t[dh]>`)
	var rows [][]string
	for _, x := range tr.FindAllStringSubmatch(s, -1) {
		var row []string
		for _, y := range cell.FindAllStringSubmatch(x[1], -1) {
			v := regexp.MustCompile(`<[^>]+>`).ReplaceAllString(y[1], "")
			row = append(row, strings.TrimSpace(html.UnescapeString(v)))
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	b, _ = json.Marshal(rows)
	return b
}
func openBrowser(u string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("cmd", "/c", "start", "", u).Start()
	case "darwin":
		_ = exec.Command("open", u).Start()
	default:
		_ = exec.Command("xdg-open", u).Start()
	}
}
