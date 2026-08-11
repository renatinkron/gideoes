const $ = s => document.querySelector(s);
const decodeHTML = s => {
  let value = String(s ?? ''), area = document.createElement('textarea');
  for (let i = 0; i < 3; i++) {
    area.innerHTML = value;
    const next = area.value;
    if (next === value) break;
    value = next;
  }
  return value;
};
const esc = s => decodeHTML(s).replace(/[&<>"']/g, x => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[x]));
let lastPlanning = [];
async function api(path) { return fetch(path).then(r => r.json()); }

const titles = {
  locais: ['Locais / Escolas', 'Cadastros gerais; pesquise por nome, endereço ou bairro.'],
  igrejas: ['Igrejas', 'Cadastros e apresentações de igrejas.'],
  igrejas_sem_apresentacao: ['Igrejas sem apresentação', 'Cadastros de igrejas apontados sem apresentação no relatório.'],
  distribuicoes: ['Distribuições', 'Cada linha representa um registro do relatório de distribuição.'],
  visitas: ['Visitas', 'Visitas registradas e pendentes.'],
  planning: ['Redistribuição', 'Locais cujo intervalo recomendado foi atingido, com turno escolar separado e equipe estimada a 100 NTs/hora por pessoa durante 50 minutos.'],
  sem_distribuicao: ['Sem distribuição', 'Locais apontados sem distribuição no relatório.'],
  duplicados: ['Nomes parecidos', 'Registros com nomes parecidos identificados no arquivo de auditoria.'],
  confrontos: ['Confrontos', 'Correspondências entre registros sem distribuição e cadastros ativos.'],
  inconsistencias: ['Inconsistências de estoque', 'Comparação dos saldos do relatório detalhado de escrituras.']
};

// ---------- Sidebar / page routing ----------
const sidebar = $('#sidebar');
const sidebarToggle = $('#sidebar-toggle');
const sidebarBackdrop = $('#sidebar-backdrop');
const pageTitle = $('#page-title');
const pageSubtitle = $('#page-subtitle');
const pageActions = $('#page-actions');
const pages = { painel: $('#page-painel'), table: $('#page-table'), import: $('#page-import'), config: $('#page-config') };

let kind = 'locais', page = 1, sortField = '', sortDir = 'asc', requestSerial = 0;
const exerciseKinds = ['distribuicoes', 'visitas', 'inconsistencias'];
const statusKinds = ['locais', 'igrejas'];
const typeKinds = ['locais', 'igrejas', 'distribuicoes'];

function isMobile() { return window.innerWidth <= 960; }

function showPage(pageName, kindName) {
  Object.values(pages).forEach(p => { p.hidden = true; });
  pages[pageName].hidden = false;
  document.body.classList.toggle('onboarding', pageName === 'import' || pageName === 'config');
  document.querySelectorAll('.sidebar-link').forEach(b => {
    const match = b.dataset.page === pageName && (pageName !== 'table' || b.dataset.kind === kindName);
    b.classList.toggle('active', match);
  });
  pageActions.innerHTML = '';
  if (pageName === 'painel') {
    pageTitle.textContent = 'Painel';
    pageSubtitle.textContent = 'Visão geral da distribuição de Novos Testamentos.';
    summary().catch(() => {});
  } else if (pageName === 'import') {
    pageTitle.textContent = 'Importar dados do portal';
    pageSubtitle.textContent = '';
  } else if (pageName === 'config') {
    pageTitle.textContent = 'Configurar planejamento';
    pageSubtitle.textContent = '';
    loadConfig();
  } else if (pageName === 'table') {
    kind = kindName;
    page = 1; sortField = ''; sortDir = 'asc';
    $('#q').value = ''; $('#exercise').value = ''; $('#statusFilter').value = ''; $('#typeFilter').value = '';
    $('#planningStock').value = 'all';
    pageTitle.textContent = titles[kind][0];
    pageSubtitle.textContent = '';
    $('#planningControls').hidden = kind !== 'planning';
    if (kind === 'duplicados') {
      const dl = document.createElement('a');
      dl.href = '/api/duplicates-exact.xlsx'; dl.setAttribute('download', '');
      dl.innerHTML = '<button class="btn btn-secondary btn-sm">Baixar nomes exatamente iguais (XLSX)</button>';
      pageActions.appendChild(dl);
    }
    if (kind === 'planning') loadPlanningToolbar().then(load);
    else { loadTypeOptions(kind); load(); }
  }
  if (isMobile()) closeMobileSidebar();
}

function openMobileSidebar() { sidebar.classList.add('mobile-open'); sidebarBackdrop.classList.add('open'); }
function closeMobileSidebar() { sidebar.classList.remove('mobile-open'); sidebarBackdrop.classList.remove('open'); }

sidebarToggle.addEventListener('click', () => {
  if (isMobile()) {
    sidebar.classList.contains('mobile-open') ? closeMobileSidebar() : openMobileSidebar();
  } else {
    sidebar.classList.toggle('collapsed');
  }
});
sidebarBackdrop.addEventListener('click', closeMobileSidebar);

document.querySelectorAll('.sidebar-link[data-page]').forEach(btn => {
  btn.addEventListener('click', () => showPage(btn.dataset.page, btn.dataset.kind));
});

// ---------- Painel (dashboard) ----------
function n(v) { return new Intl.NumberFormat('pt-BR').format(v || 0); }

async function summary() {
  const x = await api('/api/summary');
  const labels = { confrontos: 'Confrontos', distribuicoes: 'Lançamentos', duplicados: 'Nomes parecidos', igrejas: 'Igrejas', igrejas_sem_apresentacao: 'Igrejas sem apresentação', inconsistencias: 'Inconsistências', locais: 'Locais', pedidos: 'Pedidos', sem_distribuicao: 'Sem distribuição', visitas: 'Visitas' };
  $('#cards').innerHTML = Object.entries(x.counts).filter(([k]) => k !== 'distribuicoes_anuais')
    .map(([k, v]) => `<div class="kpi"><div class="kpi-label">${labels[k] || k}</div><div class="kpi-value">${n(v)}</div></div>`).join('');

  const annual = await api('/api/records?kind=distribuicoes_anuais&page_size=200'), d = annual.items || [], years = {};
  d.forEach(x => years[x.exercise] = (years[x.exercise] || 0) + Number(x.quantity || 0));
  const max = Math.max(1, ...Object.values(years));
  $('#chart').innerHTML = Object.keys(years).length
    ? Object.entries(years).map(([e, v]) => `<div class="bar-group"><div class="bar" style="height:${Math.max(4, Math.round(v / max * 165))}px"><strong>${v.toLocaleString('pt-BR')}</strong></div><div class="bar-label">${esc(e)}</div></div>`).join('')
    : '<div class="empty-state">Não há totais anuais importados.</div>';

  const distTypes = x.distribution_types || [], typeMax = Math.max(1, ...distTypes.map(t => Number(t.volume || 0)));
  $('#typeChart').innerHTML = distTypes.length
    ? distTypes.map(t => `<div class="type-row"><strong>${esc(t.type || 'Sem tipo')}</strong><div class="type-track"><div class="type-fill" style="width:${Math.max(2, Math.round(Number(t.volume || 0) / typeMax * 100))}%"></div></div><div class="type-value">${Number(t.volume || 0).toLocaleString('pt-BR')} NTs · ${t.count} registros</div></div>`).join('')
    : '<div class="empty-state">Não há distribuição individual classificada.</div>';

  $('#exercise').innerHTML = '<option value="">Todos</option>' + (x.exercises || []).map(e => `<option value="${esc(e)}">${esc(e)}</option>`).join('');
  return x;
}

async function loadTypeOptions(k) {
  const current = $('#typeFilter').value;
  $('#typeFilter').innerHTML = '<option value="">Todos</option>';
  if (!typeKinds.includes(k)) return;
  const x = await api('/api/types?kind=' + encodeURIComponent(k)).catch(() => ({ types: [] }));
  $('#typeFilter').innerHTML = '<option value="">Todos</option>' + (x.types || []).map(t => `<option value="${esc(t)}">${esc(t)}</option>`).join('');
  if ([...$('#typeFilter').options].some(o => o.value === current)) $('#typeFilter').value = current;
}

// ---------- Table page ----------
const help = titles;

function renderHead() {
  if (kind === 'inconsistencias') { $('#head').innerHTML = '<tr><th>Exercício</th><th>Origem</th><th>Produto / competência</th><th>Data</th><th>Anterior</th><th>Recebidas</th><th>Distribuídas</th><th>Enviadas</th><th>Transferências</th><th>Calculado</th><th>Informado</th><th>Diferença</th></tr>'; $('#formula').hidden = false; }
  else if (kind === 'sem_distribuicao') { $('#head').innerHTML = '<tr><th>ID sem distribuição</th><th>Local</th><th>Endereço</th><th>Registro relacionado</th><th>ID relacionado</th><th>Similaridade</th><th>Total distribuído relacionado</th></tr>'; $('#formula').hidden = true; }
  else if (kind === 'locais') { $('#head').innerHTML = '<tr><th>ID</th><th>Local</th><th>Tipo</th><th>Endereço</th><th>Status</th></tr>'; $('#formula').hidden = true; }
  else if (kind === 'igrejas') { $('#head').innerHTML = '<tr><th>ID</th><th>Igreja</th><th>Denominação</th><th>Endereço</th><th>Status</th></tr>'; $('#formula').hidden = true; }
  else if (kind === 'distribuicoes') { $('#head').innerHTML = '<tr><th>Data</th><th>Exercício</th><th>Local</th><th>Tipo</th><th>Turno</th><th>Endereço</th><th>Quantidade</th></tr>'; $('#formula').hidden = true; }
  else if (kind === 'visitas') { $('#head').innerHTML = '<tr><th>Exercício</th><th>Data</th><th>Igreja</th><th>Detalhes</th><th>Oferta</th></tr>'; $('#formula').hidden = true; }
  else if (kind === 'duplicados') { $('#head').innerHTML = '<tr><th>Registro</th><th>Nome</th><th>Endereço</th><th>Similaridade</th></tr>'; $('#formula').hidden = true; }
  else if (kind === 'confrontos') { $('#head').innerHTML = '<tr><th>ID sem distribuição</th><th>Cadastro sem distribuição</th><th>Endereço sem distribuição</th><th>ID relacionado</th><th>Cadastro relacionado</th><th>Similaridade</th></tr>'; $('#formula').hidden = true; }
  else if (kind === 'planning') { $('#head').innerHTML = '<tr><th>Local</th><th>Turno</th><th>Tipo</th><th>Regra</th><th>Última distribuição</th><th>Dias</th><th>Média anterior</th><th>Pessoas estimadas<br><small>83 NTs/turno</small></th><th>Participação</th><th>Estoque</th><th>Data sugerida</th><th>Qtd. sugerida</th><th>Situação</th></tr>'; $('#formula').hidden = true; }
  else { $('#head').innerHTML = '<tr><th>Exercício</th><th>Nome / registro</th><th>Tipo</th><th>Endereço</th><th>Status/data</th><th>Quantidade</th><th>Similaridade</th><th>Diferença</th></tr>'; $('#formula').hidden = true; }
}

function decorateHeaders() {
  let keys = {
    locais: ['external_id', 'name', 'type', 'address', 'status'],
    igrejas: ['external_id', 'name', 'type', 'address', 'status'],
    distribuicoes: ['date', 'exercise', 'name', 'type', 'status', 'address', 'quantity'],
    visitas: ['exercise', 'date', 'name', 'type', 'status'],
    duplicados: ['external_id', 'name', 'address', 'similarity'],
    sem_distribuicao: ['external_id', 'name', 'address'],
    confrontos: ['external_id', 'name', 'address', 'line', 'status', 'similarity'],
    inconsistencias: ['exercise', 'type', 'name', 'date', 'previous', 'received', 'distributed', 'sent', 'transfers', 'calculated', 'reported', 'difference'],
    planning: ['name', 'turn', 'type', 'rule', 'last_date', 'days_since', 'average_quantity', 'suggested_people', 'member_mode', 'stock', 'planned_date', 'planned_quantity', 'plan_status']
  }[kind] || [];
  document.querySelectorAll('#head th').forEach((th, i) => {
    th.dataset.sort = keys[i] || '';
    th.classList.toggle('sortable', !!keys[i]);
    th.textContent = th.textContent.replace(/ [↑↓]$/, '') + (keys[i] === sortField ? (sortDir === 'asc' ? ' ↑' : ' ↓') : '');
  });
}

async function load() {
  const requestedKind = kind, requestId = ++requestSerial;
  $('#statusFilter').closest('.field').hidden = !statusKinds.includes(requestedKind);
  $('#typeFilter').closest('.field').hidden = !typeKinds.includes(requestedKind);
  $('#exercise').closest('.field').hidden = !exerciseKinds.includes(requestedKind);
  renderHead(); decorateHeaders();
  const p = new URLSearchParams({ kind: requestedKind, q: $('#q').value, exercise: $('#exercise').value, status: $('#statusFilter').value, type: $('#typeFilter').value, from: $('#planningFrom').value, to: $('#planningTo').value, stock: $('#planningStock').value, page, page_size: 25, sort: sortField, dir: sortDir });
  const payload = await api(requestedKind === 'planning' ? '/api/planning?' + p : '/api/records?' + p);
  if (requestId !== requestSerial || requestedKind !== kind) return;
  const d = payload.items || [];
  if (kind === 'planning') lastPlanning = d;
  if (!d.length) { $('#rows').innerHTML = '<tr><td colspan=10 class="empty-state">Nenhum registro para este filtro.</td></tr>'; $('#foot').innerHTML = ''; $('#pageinfo').textContent = '0 registros'; return; }

  if (kind === 'inconsistencias') { $('#rows').innerHTML = d.map(x => `<tr class=clickable data-record='${esc(JSON.stringify(x))}'><td>${esc(x.exercise)}</td><td>${esc(x.type)}</td><td><b>${esc(x.name || 'Não informado')}</b><small>Ver composição</small></td><td>${esc(x.date || 'Não informada')}</td><td>${x.previous}</td><td>${x.received}</td><td>${x.distributed}</td><td>${x.sent}</td><td>${x.transfers}</td><td>${x.calculated}</td><td>${x.reported}</td><td class=${x.difference > 0 ? 'negative' : x.difference < 0 ? 'positive' : ''}>${x.difference > 0 ? '+' : ''}${x.difference}</td></tr>`).join(''); }
  else if (kind === 'sem_distribuicao') { $('#rows').innerHTML = d.map(x => `<tr class="clickable" data-record='${esc(JSON.stringify(x))}'><td>${esc(x.external_id)}</td><td>${esc(x.name)}</td><td>${esc(x.address)}</td><td>${esc(x.match_name || 'Nenhum relacionado')}</td><td>${x.match_id ? `<span class=id-pill>${esc(x.match_id)}</span>` : '-'}</td><td>${x.match_similarity ? Number(x.match_similarity).toFixed(1) + '%' : '-'}</td><td>${x.match_distribution_total || 0}</td></tr>`).join(''); }
  else if (kind === 'locais') { $('#rows').innerHTML = d.map(x => `<tr class="record-row" data-name="${esc(x.name)}"><td>${esc(x.external_id)}</td><td><b>${esc(x.name)}</b></td><td>${esc(x.type)}</td><td>${esc(x.address)}</td><td>${esc(x.status)}</td></tr>`).join(''); }
  else if (kind === 'igrejas') { $('#rows').innerHTML = d.map(x => `<tr class="clickable" data-record='${esc(JSON.stringify(x))}'><td>${esc(x.external_id)}</td><td><b>${esc(x.name)}</b></td><td>${esc(x.type)}</td><td>${esc(x.address)}</td><td>${esc(x.status)}</td></tr>`).join(''); }
  else if (kind === 'distribuicoes') { $('#rows').innerHTML = d.map(x => `<tr class="clickable" data-name="${esc(x.name)}"><td>${esc(x.date)}</td><td>${esc(x.exercise)}</td><td><b>${esc(x.name)}</b></td><td>${esc(x.type)}</td><td>${esc(x.status || 'Único')}</td><td>${esc(x.address)}</td><td>${x.quantity || 0}</td></tr>`).join(''); }
  else if (kind === 'visitas') { $('#rows').innerHTML = d.map(x => `<tr class="clickable" data-record='${esc(JSON.stringify(x))}'><td>${esc(x.exercise)}</td><td>${esc(x.date)}</td><td><b>${esc(x.name)}</b></td><td>${esc(x.type)}</td><td>${esc(x.status)}</td></tr>`).join(''); }
  else if (kind === 'duplicados') { $('#rows').innerHTML = d.map(x => `<tr class="clickable" data-name="${esc(x.name)}"><td>${esc(x.external_id || x.id)}</td><td><b>${esc(x.name)}</b></td><td>${esc(x.address)}</td><td>${x.similarity ? Number(x.similarity).toFixed(1) + '%' : '-'}</td></tr>`).join(''); }
  else if (kind === 'confrontos') { $('#rows').innerHTML = d.map(x => `<tr class="clickable" data-record='${esc(JSON.stringify(x))}'><td>${esc(x.external_id)}</td><td><b>${esc(x.name)}</b></td><td>${esc(x.address)}</td><td>${esc(x.line)}</td><td>${esc(x.status)}</td><td>${x.similarity ? Number(x.similarity).toFixed(1) + '%' : '-'}</td></tr>`).join(''); }
  else if (kind === 'planning') { $('#rows').innerHTML = d.map((x,i) => { let priority = x.type === 'Igrejas' ? 'Visita anual' : (x.stock_status || 'estoque a confirmar'); return `<tr class="clickable" data-name="${esc(x.name)}" data-plan-index="${i}"><td><b>${esc(x.name)}</b><small>${esc(x.address)}</small></td><td>${esc(x.turn || 'Único')}</td><td>${esc(x.type)}</td><td>${esc(x.rule)}</td><td data-sort-value="${esc(x.last_date || '')}">${esc(x.last_date || 'Nunca')}</td><td data-sort-value="${x.days_since || 0}">${x.days_since || 0}/${x.interval_days}</td><td data-sort-value="${x.average_quantity || 0}">${x.average_quantity || 0} NTs</td><td data-sort-value="${x.suggested_people || 1}">${x.suggested_people || 1}</td><td data-sort-value="${esc(x.member_mode || 'Gideões')}">${esc(x.member_mode || 'Gideões')}</td><td data-sort-value="${x.stock || 0}">${esc(x.product)}: ${x.type === 'Igrejas' ? '—' : (x.stock || 0)}</td><td data-sort-value="${esc(x.planned_date || '')}"><input class="input plan-date" type="date" value="${esc(toISODate(x.planned_date))}" ${x.plan_status !== 'sugerido' ? 'disabled' : ''}></td><td data-sort-value="${x.planned_quantity || 0}"><input class="input plan-qty" type="number" min="0" value="${x.planned_quantity || 0}" ${x.plan_status !== 'sugerido' ? 'disabled' : ''}></td><td data-sort-value="${esc(x.plan_status || '')}" class=${x.plan_status === 'sugerido' ? 'positive' : x.eligible ? 'negative' : ''}>${esc(x.plan_status || priority)}</td></tr>`; }).join(''); }
  else { $('#rows').innerHTML = d.map(x => `<tr><td>${esc(x.exercise)}</td><td><b>${esc(x.name)}</b></td><td>${esc(x.type)}</td><td>${esc(x.address)}</td><td>${esc(x.status || x.date)}</td><td>${x.quantity || ''}</td><td>${x.similarity ? x.similarity + '%' : ''}</td><td>${x.difference || ''}</td></tr>`).join(''); }

  renderFooter(kind, payload, d);
  installResizableTables();
  $('#explain').textContent = kind === 'planning'
    ? `${help[kind][1]} ${payload.target_total ? `Alvo: ${n(payload.target_total)} NTs · entregue: ${n(payload.delivered_total)} · restante: ${n(payload.remaining_total)}. ` : ''}Disponíveis: ${d.filter(x => x.eligible).length}; aguardando intervalo: ${d.filter(x => !x.eligible).length}. O estoque é um snapshot do relatório mais recente e fica sinalizado quando há inconsistência.`
    : (help[kind] ? help[kind][1] : '');
  $('#pageinfo').textContent = kind === 'planning' ? `${d.length} locais/turnos avaliados em ${payload.as_of}` : `Página ${payload.page} de ${payload.pages} · ${payload.total} registros`;
  $('#prev').disabled = kind === 'planning' || page <= 1;
  $('#next').disabled = kind === 'planning' || page >= payload.pages;

  document.querySelectorAll('.record-row').forEach(row => row.onclick = () => openPlace(row.dataset.name));
  document.querySelectorAll('#rows .clickable').forEach(row => row.onclick = e => {
    if (e.target.closest('input')) return;
    let x = row.dataset.record ? JSON.parse(row.dataset.record) : null;
    if (kind === 'distribuicoes' || kind === 'planning') openPlace(row.dataset.name);
    else if (kind === 'duplicados') openSimilar(row.dataset.name);
    else if (kind === 'igrejas' || kind === 'visitas') openRecord(x);
    else if (kind === 'confrontos') openConfront(x);
    else if (kind === 'inconsistencias') openStock(x);
    else if (kind === 'sem_distribuicao') openSemMatch(x);
  });
}

let searchTimer;
$('#q').oninput = () => { page = 1; clearTimeout(searchTimer); searchTimer = setTimeout(load, 250); };
$('#exercise').onchange = () => { page = 1; load(); };
$('#statusFilter').onchange = () => { page = 1; load(); };
$('#typeFilter').onchange = () => { page = 1; load(); };
$('#prev').onclick = () => { if (page > 1) { page--; load(); } };
$('#next').onclick = () => { page++; load(); };

document.addEventListener('click', e => {
  let th = e.target.closest('#head th');
  if (!th || !th.dataset.sort) return;
  let key = th.dataset.sort;
  if (sortField === key) sortDir = sortDir === 'asc' ? 'desc' : 'asc'; else { sortField = key; sortDir = 'asc'; }
  page = 1;
  if (kind === 'planning') sortPlanningRows(key, sortDir); else load();
});

function toISODate(v) { if (!v) return ''; const m = String(v).match(/^(\d{2})\/(\d{2})\/(\d{4})$/); return m ? `${m[3]}-${m[2]}-${m[1]}` : v; }
async function saveCurrentPlanning() {
  if (kind !== 'planning') return false;
  const rows = [...document.querySelectorAll('#rows tr[data-plan-index]')];
  const payload = rows.map(row => { const x = lastPlanning[Number(row.dataset.planIndex)] || {}; return {PlanKey:`${x.id}|${x.turn || ''}`,PlanDate:row.querySelector('.plan-date')?.value || toISODate(x.planned_date),LocalID:x.id,LocalName:x.name,Type:x.type,Turn:x.turn,Quantity:Number(row.querySelector('.plan-qty')?.value || 0),MemberMode:x.member_mode,Status:'revisado',Note:''}; }).filter(x => x.Quantity > 0 && x.PlanDate);
  const r = await fetch('/api/plans',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(payload)});
  $('#explain').textContent = r.ok ? `Plano salvo: ${payload.length} itens.` : await r.text();
  return r.ok;
}
$('#savePlanning').addEventListener('click', saveCurrentPlanning);
$('#downloadPlanningPDF').addEventListener('click', async () => { if (await saveCurrentPlanning()) window.location.href = '/api/plans.pdf'; });

function renderFooter(kind, payload, d) {
  let cols = document.querySelectorAll('#head th').length;
  if (!cols) return;
  let text = kind === 'distribuicoes' ? `Total: ${(payload.quantity_total || 0).toLocaleString('pt-BR')} NTs` : `Total: ${(payload.total ?? d.length).toLocaleString('pt-BR')} registros`;
  if (kind === 'inconsistencias') { let s = k => d.reduce((n, x) => n + Number(x[k] || 0), 0); text += ` · Página: ant. ${s('previous')} · rec. ${s('received')} · dist. ${s('distributed')} · diferença ${s('difference') > 0 ? '+' : ''}${s('difference')}`; }
  if (kind === 'planning') text += ` · ${(d.filter(x => x.eligible).length)} disponíveis · ${(payload.planned_total || 0).toLocaleString('pt-BR')} NTs sugeridos`;
  $('#foot').innerHTML = `<tr><td colspan="${cols}">${text}</td></tr>`;
}

function sortCellValue(v) { let m = v.match(/^(\d{2})\/(\d{2})\/(\d{4})$/); if (m) return Number(m[3] + m[2] + m[1]); let n = Number(v.replace(/[^0-9-]/g, '')); return Number.isNaN(n) ? null : n; }
function sortPlanningRows(key, dir) {
  let keys = ['name', 'turn', 'type', 'rule', 'last_date', 'days_since', 'average_quantity', 'suggested_people', 'member_mode', 'stock', 'planned_date', 'planned_quantity', 'plan_status'], idx = keys.indexOf(key);
  if (idx < 0) return;
  let body = $('#rows'), rows = [...body.querySelectorAll('tr')];
  rows.sort((a, b) => { let ac = a.children[idx], bc = b.children[idx]; let av = ac?.dataset.sortValue ?? ac?.textContent.trim() ?? '', bv = bc?.dataset.sortValue ?? bc?.textContent.trim() ?? ''; let an = sortCellValue(av), bn = sortCellValue(bv); let cmp = an === null || bn === null ? av.localeCompare(bv, 'pt-BR') : an - bn; return dir === 'asc' ? cmp : -cmp; });
  rows.forEach(r => body.appendChild(r));
}

async function loadPlanningToolbar() {
  $('#planningControls').hidden = false;
  const c = await api('/api/config').catch(() => ({}));
  if (c.year_start) $('#planningFrom').value = c.year_start;
  if (c.year_end) $('#planningTo').value = c.year_end;
  if (!$('#planningFrom').value || !$('#planningTo').value) {
    let d = new Date(), e = new Date(d); e.setDate(e.getDate() + 40);
    let iso = x => new Date(x.getTime() - x.getTimezoneOffset() * 60000).toISOString().slice(0, 10);
    $('#planningFrom').value = iso(d); $('#planningTo').value = iso(e);
  }
}
$('#planningFrom').onchange = load; $('#planningTo').onchange = load; $('#planningStock').onchange = load;

// ---------- Drawer ----------
const backdrop = $('#backdrop'), drawer = $('#drawer'), drawerTitle = $('#drawer-title'), drawerBody = $('#drawer-body'), closeBtn = $('#close');

function renderHistory(items) {
  if (!items.length) return '<p class="muted">Nenhuma distribuição individual encontrada.</p>';
  let max = Math.max(1, ...items.map(i => i.quantity || 0));
  return `<div class="drawer-chart">${items.map(i => `<div class="bar-group"><div class="mini-bar" style="height:${Math.max(3, Math.round((i.quantity || 0) / max * 96))}px"><span>${i.quantity || 0}</span></div><div class="bar-label">${esc(i.date || i.exercise)}</div></div>`).join('')}</div><div class="table-scroll" style="max-height:260px"><table class="drawer-table"><tr><th>Data</th><th>Exercício</th><th>Tipo</th><th>Qtd.</th></tr>${items.map(i => `<tr><td>${esc(i.date)}</td><td>${esc(i.exercise)}</td><td>${esc(i.type)}</td><td>${i.quantity || 0}</td></tr>`).join('')}</table></div>`;
}

function installResizableTables(root = document) {
  root.querySelectorAll('table').forEach((table, index) => {
    if (table.dataset.resizeReady) return;
    table.dataset.resizeReady = '1';
    const scope = root === drawerBody ? 'drawer' : kind;
    const key = table.dataset.resizeKey || `gideoes-column-widths-${scope}-${index}`;
    let saved = {};
    try { saved = JSON.parse(localStorage.getItem(key) || '{}'); } catch {}
    table.style.tableLayout = 'fixed';
    [...table.querySelectorAll('thead th, tr:first-child th')].forEach((th, i) => {
      if (saved[i]) th.style.width = `${saved[i]}px`;
      const grip = document.createElement('span');
      grip.className = 'column-resizer'; grip.title = 'Arraste para ajustar a largura';
      grip.addEventListener('click', e => { e.preventDefault(); e.stopPropagation(); });
      grip.addEventListener('mousedown', e => {
        e.preventDefault(); e.stopPropagation();
        const startX = e.clientX, startWidth = th.getBoundingClientRect().width;
        const move = ev => { th.style.width = `${Math.max(72, startWidth + ev.clientX - startX)}px`; };
        const up = () => {
          const widths = {}; [...table.querySelectorAll('thead th, tr:first-child th')].forEach((h, n) => { widths[n] = Math.round(h.getBoundingClientRect().width); });
          try { localStorage.setItem(key, JSON.stringify(widths)); } catch {}
          document.removeEventListener('mousemove', move); document.removeEventListener('mouseup', up);
        };
        document.addEventListener('mousemove', move); document.addEventListener('mouseup', up);
      });
      th.appendChild(grip);
    });
  });
}
function openDrawer() { drawer.scrollTop = 0; drawer.classList.add('open'); backdrop.classList.add('open'); requestAnimationFrame(() => installResizableTables(drawerBody)); }
function closeDrawer() { drawer.classList.remove('open'); backdrop.classList.remove('open'); }
closeBtn.onclick = closeDrawer; backdrop.onclick = closeDrawer;

async function openPlace(name) {
  if (!name) return;
  let x = await api('/api/place?name=' + encodeURIComponent(name));
  drawerTitle.textContent = name;
  drawerBody.innerHTML = `<div class="drawer-card"><p>Total distribuído nos lançamentos: <b>${(x.total_quantity || 0).toLocaleString('pt-BR')} NTs</b></p>${renderHistory(x.items || [])}</div>`;
  openDrawer();
}
async function openSemMatch(x) {
  if (!x) return;
  drawerTitle.textContent = 'Sem distribuição e cadastro relacionado';
  let relatedBody = '<div class="drawer-card"><p class="muted">Nenhum cadastro semelhante encontrado automaticamente (abaixo do limiar de 75% de similaridade).</p></div>';
  if (x.match_name) {
    let related = await api('/api/place?name=' + encodeURIComponent(x.match_name));
    relatedBody = `<div class="drawer-card"><h3>Cadastro relacionado</h3><p><b>ID:</b> ${esc(x.match_id || '-')} · <b>${esc(x.match_name)}</b></p><p>${esc(x.match_address || '')}</p><p>Similaridade: <b>${x.match_similarity ? Number(x.match_similarity).toFixed(1) + '%' : '-'}</b></p><p>Total distribuído: <b>${Number(related.total_quantity || x.match_distribution_total || 0).toLocaleString('pt-BR')} NTs</b></p>${renderHistory(related.items || [])}</div>`;
  }
  drawerBody.innerHTML = `<div class="drawer-card"><h3>Sem distribuição</h3><p><b>ID:</b> ${esc(x.external_id)} · <b>${esc(x.name)}</b></p><p>${esc(x.address)}</p></div>${relatedBody}`;
  openDrawer();
}
function openRecord(x) {
  if (!x) return;
  drawerTitle.textContent = x.name || 'Detalhes do registro';
  drawerBody.innerHTML = `<div class="drawer-card"><p><b>Exercício:</b> ${esc(x.exercise || '-')}</p><p><b>Data:</b> ${esc(x.date || '-')}</p><p><b>Endereço:</b> ${esc(x.address || '-')}</p><p><b>Detalhes:</b> ${esc(x.type || '-')}</p><p><b>Status/oferta:</b> ${esc(x.status || '-')}</p></div>`;
  openDrawer();
}
function openStock(x) {
  if (!x) return;
  drawerTitle.textContent = 'Detalhe da inconsistência';
  let delta = Number(x.difference || 0);
  drawerBody.innerHTML = `<div class="drawer-card"><h3>${esc(x.name || 'Produto/competência')}</h3><p><b>Exercício:</b> ${esc(x.exercise)}</p><p><b>Data:</b> ${esc(x.date || 'Não informada pelo relatório')}</p><p><b>Origem:</b> ${esc(x.type)}</p><div class="formula-box">Saldo calculado = ${x.previous} + ${x.sent} + ${x.transfers} − ${x.realized} = <b>${x.calculated}</b><br>Saldo informado = <b>${x.reported}</b><br>Diferença = informado − calculado = <b class=${delta > 0 ? 'negative' : delta < 0 ? 'positive' : ''}>${delta > 0 ? '+' : ''}${delta}</b></div><details><summary>Valores brutos extraídos</summary><p class="muted">${esc(x.line || 'Não disponível')}</p></details></div>`;
  openDrawer();
}
async function openConfront(x) {
  if (!x) return;
  let related = await api('/api/place?name=' + encodeURIComponent(x.status || ''));
  drawerTitle.textContent = 'Confronto de cadastros';
  drawerBody.innerHTML = `<div class="drawer-card"><h3>Sem distribuição</h3><p><b>ID:</b> ${esc(x.external_id)} · <b>${esc(x.name)}</b></p><p>${esc(x.address)}</p><p>Similaridade: <b>${Number(x.similarity || 0).toFixed(1)}%</b></p></div><div class="drawer-card"><h3>Cadastro relacionado</h3><p><b>ID:</b> ${esc(x.line)} · <b>${esc(x.status)}</b></p><p>Total distribuído: <b>${Number(related.total_quantity || 0).toLocaleString('pt-BR')} NTs</b></p>${renderHistory(related.items || [])}</div>`;
  openDrawer();
}
async function openSimilar(name) {
  let x = await api('/api/similar?name=' + encodeURIComponent(name));
  drawerTitle.textContent = 'Registros próximos e histórico';
  drawerBody.innerHTML = (x.items || []).map(i => `<div class="drawer-card"><h3>${esc(i.name)}</h3><p><b>ID:</b> ${esc(i.id || '-')} · Similaridade: <b>${Number(i.similarity || 0).toFixed(1)}%</b></p><p>${esc(i.address || '')}</p><p>Total distribuído: <b>${Number(i.distribution_total || 0).toLocaleString('pt-BR')} NTs</b></p></div>`).join('') || '<div class="empty-state">Nenhum registro próximo encontrado.</div>';
  openDrawer();
}

// ---------- Import (login-style) page ----------
const statusEl = $('#status');
function setStatus(msg, kind) {
  statusEl.textContent = msg;
  statusEl.className = 'auth-status' + (kind ? ' ' + kind : '');
}
$('#extract').addEventListener('click', async () => {
  const user = $('#user').value.trim(), pass = $('#pass').value;
  if (!user || !pass) { setStatus('Informe usuário e senha do portal.', 'err'); return; }
  setStatus('Consultando o portal...');
  $('#extract').disabled = true;
  try {
    const r = await fetch('/api/extract', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ User: user, Password: pass, Field: $('#field').value, From: +$('#from').value, To: +$('#to').value })
    });
    if (!r.ok) { const msg = await r.text().catch(() => ''); setStatus(msg || 'Não foi possível importar. Verifique as credenciais.', 'err'); return; }
    const payload = await r.json().catch(() => ({}));
    $('#pass').value = '';
    setStatus(payload.message || 'Importação concluída.', 'ok');
    await summary();
    setTimeout(() => showPage('config'), 500);
  } catch {
    setStatus('Falha de conexão com o portal.', 'err');
  } finally {
    $('#extract').disabled = false;
  }
});
$('#skip-import').addEventListener('click', async e => { e.preventDefault(); const c = await api('/api/config'); showPage(c.configured ? 'painel' : 'config'); });

async function loadConfig() {
  const c = await api('/api/config');
  $('#cfgField').value = c.field || '859'; $('#cfgYearStart').value = c.year_start || ''; $('#cfgYearEnd').value = c.year_end || '';
  $('#cfgRecessStart').value = c.recess_start || ''; $('#cfgRecessEnd').value = c.recess_end || '';
  $('#cfgTarget').value = c.target_total || 0; $('#cfgMonthly').value = c.monthly_target || 0;
  $('#cfgSplit').checked = c.split_members !== false;
  $('#cfgRules').value = c.rules_json && c.rules_json !== '{}' ? c.rules_json : JSON.stringify({escola:1095,universidade:1095,hotel:182,militar:365,pris:365,clinica:91,hospital:30,asilo:30,escritorio:365}, null, 2);
}
$('#saveConfig').addEventListener('click', async () => {
  const status = $('#configStatus'); status.textContent = 'Salvando...';
  const body = {Field:$('#cfgField').value,YearStart:$('#cfgYearStart').value,YearEnd:$('#cfgYearEnd').value,RecessStart:$('#cfgRecessStart').value,RecessEnd:$('#cfgRecessEnd').value,MonthlyTarget:+$('#cfgMonthly').value||0,TargetTotal:+$('#cfgTarget').value||0,SplitMembers:$('#cfgSplit').checked,TargetGideons:0,TargetAuxiliaries:0,RulesJSON:$('#cfgRules').value};
  const r = await fetch('/api/config',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
  status.textContent = r.ok ? 'Configuração salva.' : await r.text(); status.className = 'auth-status '+(r.ok?'ok':'err'); if(r.ok) setTimeout(()=>showPage('painel'),400);
});
$('#printPlanning').addEventListener('click', () => { const w=window.open('','_blank'); if(!w)return; w.document.write(`<html><head><title>Plano de distribuições - Gideões Dashboard</title><style>body{font:12px Arial;color:#111}h1{font-size:20px}table{width:100%;border-collapse:collapse}th,td{border:1px solid #bbb;padding:6px;text-align:left}th{background:#eee}small{display:block;color:#555}@media print{button{display:none}}</style></head><body><h1>Plano de distribuições</h1><p>Gideões Dashboard · gerado em ${new Date().toLocaleString('pt-BR')}</p><table>${$('#head').outerHTML}${$('#rows').outerHTML}</table><script>window.onload=()=>window.print()<\/script></body></html>`); w.document.close(); });

// ---------- Boot ----------
(async function boot() {
  document.querySelector('.sidebar-link[data-page="painel"]').classList.add('active');
  try {
    const x = await summary();
    const total = Object.values(x.counts || {}).reduce((a, b) => a + b, 0);
    const c = await api('/api/config');
    showPage(total === 0 ? 'import' : (c.configured ? 'painel' : 'config'));
  } catch {
    showPage('import');
  }
})();
