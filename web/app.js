// ── State Management ────────────────────────────────────────────────
const STATE = {
    rawJobs: [],        // All jobs fetched from API
    filteredJobs: [],   // After applying client-side category/search filters
    stats: null,
    queue: '',
    viewMode: 'feed',   // 'feed' | 'kanban'
    categories: [],
    companies: [], pinned: [], pinnedOnly: false,
    onlyRelevant: true, // Default: hide noise (< 5.0 or skip)
    search: '',
    kanbanCity: '',
    kanbanMinScore: 0,
    action: '',
    status: 'new',
    maxAgeHours: '',    // '' | '24' | '72' | '168'
    sort: 'fresh_score',      // 'score' | 'fresh_score' | 'date'
    limit: 20,
    page: 1,
    selectedJob: null,
    marketSkillsOpen: false,
    marketSkillsDays: 30,
    marketSkillsCache: {},
    marketSkillsLoading: false
}

// ── Kanban Columns Configuration ──────────────────────────────────
const KANBAN_COLUMNS = [
    { id: 'new',       label: 'Yeni',      color: 'border-cyan-500/30 text-cyan-300 bg-cyan-500/10' },
    { id: 'applied',   label: 'Başvuruldu',        color: 'border-emerald-500/30 text-emerald-300 bg-emerald-500/10' },
    { id: 'interview', label: 'Mülakat',           color: 'border-purple-500/30 text-purple-300 bg-purple-500/10' },
    { id: 'offer',     label: 'Teklif',            color: 'border-amber-500/30 text-amber-300 bg-amber-500/10' },
    { id: 'rejected',  label: 'Reddedildi',        color: 'border-rose-500/30 text-rose-300 bg-rose-500/10' },
    { id: 'skipped',   label: 'Atlandı / Arşiv',   color: 'border-slate-600/40 text-slate-400 bg-slate-800/40' }
]

const STATUS_LABELS = {
    new:       'Yeni',
    applied:   'Başvuruldu',
    interview: 'Mülakat',
    offer:     'Teklif ',
    rejected:  'Reddedildi',
    skipped:   'Atlandı'
}

// ── Source Configuration Mapping ──────────────────────────────────
const SOURCE_META = {
    linkedin:        { label: 'LinkedIn',         badge: 'bg-blue-600/15 text-blue-400 border-blue-500/30' },
    indeed:          { label: 'Indeed',           badge: 'bg-sky-600/15 text-sky-300 border-sky-500/30' },
    lever:           { label: 'Lever ATS',        badge: 'bg-amber-500/15 text-amber-300 border-amber-500/30' },
    greenhouse:      { label: 'Greenhouse ATS',   badge: 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30' },
    smartrecruiters: { label: 'SmartRecruiters',  badge: 'bg-purple-500/15 text-purple-300 border-purple-500/30' },
    ashby:           { label: 'Ashby ATS',        badge: 'bg-teal-500/15 text-teal-300 border-teal-500/30' },
    techcareer:      { label: 'techcareer.net',   badge: 'bg-pink-500/15 text-pink-300 border-pink-500/30' },
    coderspace:      { label: 'Coderspace ',    badge: 'bg-orange-500/15 text-orange-300 border-orange-500/30' },
    kariyer_net:     { label: 'Kariyer.net',      badge: 'bg-fuchsia-500/15 text-fuchsia-300 border-fuchsia-500/30' },
    arbeitnow:       { label: 'Arbeitnow EU',     badge: 'bg-indigo-500/15 text-indigo-300 border-indigo-500/30' },
    eurocontrol:     { label: 'EUROCONTROL ',   badge: 'bg-cyan-500/20 text-cyan-300 border-cyan-400/40' }
}

// ── API Helpers ───────────────────────────────────────────────────
async function requestJSON(url, options = {}, defaultError = 'İstek başarısız') {
    const r = await fetch(url, options)
    if (r.status === 204) return null
    const data = await r.json().catch(() => ({}))
    if (!r.ok) {
        throw new Error(data.error || `${defaultError} (HTTP ${r.status})`)
    }
    return data
}

const API = {
    getJobs: async () => {
        const pageSize = 1000
        let offset = 0
        const allJobs = []
        const seenIds = new Set()
        let total = 0

        while (true) {
            const page = await requestJSON(
                `/api/jobs?limit=${pageSize}&offset=${offset}`,
                {},
                'İlanlar yüklenemedi'
            )
            const batch = Array.isArray(page && page.jobs) ? page.jobs : []
            if (page && typeof page.total === 'number') {
                total = page.total
            }
            for (const job of batch) {
                if (!job || job.id == null || seenIds.has(job.id)) continue
                seenIds.add(job.id)
                allJobs.push(job)
            }

            offset += batch.length
            if (batch.length < pageSize || (total > 0 && offset >= total)) {
                break
            }
        }

        return { jobs: allJobs, total: allJobs.length }
    },
    getJob: (id) => requestJSON(`/api/jobs/${encodeURIComponent(id)}`, {}, 'İlan detayı alınamadı'),
    getStats: () => requestJSON('/api/stats', {}, 'İstatistikler yüklenemedi'),
    getMarketSkills: (days = 30) => requestJSON(`/api/market-skills?days=${encodeURIComponent(days)}`, {}, 'Piyasa yetenek analizi alınamadı'),
    updateStatus: (id, status, reason) => requestJSON(`/api/jobs/${encodeURIComponent(id)}/status`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ status, skip_reason: reason })
    }, 'Durum güncellenemedi'),
    updateTracking: (id, payload) => requestJSON(`/api/jobs/${encodeURIComponent(id)}/tracking`, {
        method: 'PATCH',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
    }, 'Takip bilgileri kaydedilemedi'),
    deleteJob: (id) => requestJSON(`/api/jobs/${encodeURIComponent(id)}`, { method: 'DELETE' }, 'İlan silinemedi'),
    clearAll: () => requestJSON('/api/jobs', { method: 'DELETE', headers: { 'X-Confirm': 'true' } }, 'Takipsiz ilanlar temizlenemedi'),
    tailorJob: (id, force = false) => requestJSON(`/api/jobs/${encodeURIComponent(id)}/tailor${force ? '?refresh=true' : ''}`, {
        method: 'POST'
    }, 'İşlem başarısız'),
    interviewPrep: (id, force = false) => requestJSON(`/api/jobs/${encodeURIComponent(id)}/interview-prep${force ? '?refresh=true' : ''}`, {
        method: 'POST'
    }, 'Mülakat kiti üretilemedi'),
    outreachJob: (id, force = false) => requestJSON(`/api/jobs/${encodeURIComponent(id)}/outreach${force ? '?refresh=true' : ''}`, {
        method: 'POST'
    }, 'Outreach üretilemedi')
}

// ── Initialization ────────────────────────────────────────────────
let isLoadingJobs = false
// Ignore list snapshots started before a successful write.
let jobsRevision = 0
const pendingStatuses = new Set()

document.addEventListener('DOMContentLoaded', () => {
    const outreachNoteEl = document.getElementById('outreach-linkedin-note')
    if (outreachNoteEl) {
        outreachNoteEl.addEventListener('input', (e) => {
            updateOutreachNoteCounter(e.target.value)
        })
    }
    const menu = document.getElementById('job-menu')
    document.addEventListener('click', e => { if (!menu.contains(e.target)) menu.open = false })
    document.addEventListener('keydown', e => { if (e.key === 'Escape') menu.open = false })
    const narrow = window.matchMedia('(max-width: 760px)')
    const syncSidebar = () => { document.getElementById('job-filters').open = !narrow.matches }
    narrow.addEventListener('change', syncSidebar)
    syncSidebar()
    restoreFilters()
    syncControls()
    load(true)

    // Lightweight stats checks, plus full reconciliation for edits that do not affect stats.
    let polling = false
    let checks = 0
    async function poll() {
        if (document.hidden || isLoadingJobs || draggedJobId || polling) return
        polling = true
        try {
            if (++checks >= 4 || JSON.stringify(await API.getStats()) !== lastStatsSnapshot) {
                if (document.hidden || isLoadingJobs || draggedJobId) return
                checks = 0
                await load(false)
            }
        } catch {
            if (!document.hidden && !draggedJobId) await load(false)
        } finally {
            polling = false
        }
    }
    setInterval(poll, 30000)
    document.addEventListener('visibilitychange', poll)
})

let lastStatsSnapshot = ''
let sourceRequest = 0
async function refreshSources() {
    const version = ++sourceRequest
    try {
        const payload = await requestJSON('/api/source-status', {}, 'Tarama bilgisi alınamadı')
        if (version !== sourceRequest) return
        const rows = Array.isArray(payload.sources) ? payload.sources : []
        const details = document.getElementById('scan-status')
        const samples = Array.isArray(payload.rejections) ? payload.rejections.slice(0,5) : []
        details.hidden = !rows.length && !samples.length
        const names = {partial:'Kısmi', failed:'Hata', completed:'Tamamlandı', empty:'Sonuç yok'}
        document.getElementById('scan-report').innerHTML = rows.map(item => {
            const time = parseValidDate(item.at)?.toLocaleString('tr-TR') || '—'
            return `<div><strong>${escapeHtml(item.name)}</strong> · ${escapeHtml(time)} · ${names[item.status] || 'Bilinmiyor'} · ${Number(item.queued)||0} kuyrukta · ${Number(item.attempted)||0} deneme · ${Number(item.errors)||0} hata</div>`
        }).join('')
        if (samples.length) {
            document.getElementById('scan-report').innerHTML += '<strong>Son ön filtre retleri</strong>' +
                samples.map(sample => '<div>' + escapeHtml(sample) + '</div>').join('')
        }
        const failures = rows.filter(r => ['failed','partial'].includes(r.status)).length
        document.getElementById('scan-label').textContent = 'Kaynaklar' + (failures ? ' · ' + failures + ' hata' : '')
    } catch (_) {
        if (version === sourceRequest) document.getElementById('scan-status').hidden = true
    }
}

async function load(showLoading = false) {
    if (isLoadingJobs) return
    isLoadingJobs = true
    const revision = jobsRevision
    try {
        if (showLoading && STATE.viewMode === 'feed' && !STATE.rawJobs.length) renderLoadingState()
        
        const [jobsRes, statsRes] = await Promise.all([
            API.getJobs(),
            API.getStats()
        ])

        if (revision !== jobsRevision || (!showLoading && draggedJobId)) return

        STATE.rawJobs = jobsRes.jobs || []
        lastStatsSnapshot = JSON.stringify(statsRes)
        STATE.stats = statsRes
        recomputeStatsFromRawJobs()
        updateSourceRecency()
        refreshSources()
        
        updateStatsNavbar()
        applyFilters(showLoading)
    } catch (err) {
        console.error('Veri yüklenemedi:', err)
        toast(`Veriler yüklenirken hata oluştu: ${err.message}`, 'error')
    } finally {
        isLoadingJobs = false
    }
}

// ── Stats Navbar Update ───────────────────────────────────────────
function recomputeStatsFromRawJobs() {
    const scored = (STATE.rawJobs || []).filter(j => typeof j.match_score === 'number')
    let applyCount = 0
    let watchCount = 0
    let skipCount = 0
    let scoreSum = 0
    let topScore = 0

    for (const j of scored) {
        const action = (j.ai_action || '').toLowerCase()
        if (action === 'apply') applyCount++
        else if (action === 'watch') watchCount++
        else if (action === 'skip') skipCount++

        scoreSum += j.match_score
        if (j.match_score > topScore) topScore = j.match_score
    }

    STATE.stats = {
        ...(STATE.stats || {}),
        total_jobs: STATE.rawJobs.length,
        apply_count: applyCount,
        watch_count: watchCount,
        skip_count: skipCount,
        avg_score: scored.length > 0 ? scoreSum / scored.length : 0,
        top_score: topScore
    }
}

function updateStatsNavbar() {
    const s = STATE.stats || {}
    document.getElementById('nav-total').textContent = s.total_jobs || 0
    document.getElementById('nav-apply').textContent = s.apply_count || 0
    document.getElementById('nav-watch').textContent = s.watch_count || 0
    document.getElementById('nav-avg').textContent = (s.avg_score || 0).toFixed(1)
}

// ── Category Tab Counts ───────────────────────────────────────────
function passesRelevantFilter(j) {
    if (STATE.viewMode === 'kanban' && j.status && j.status !== 'new') return true
    if (j.status && j.status !== 'new' && j.status !== 'skipped') return true
    if ((STATE.action || '').toLowerCase() === 'skip' && (j.ai_action || '').toLowerCase() === 'skip') return true
    if ((STATE.status || '').toLowerCase() === 'skipped' && (j.status || '').toLowerCase() === 'skipped') return true
    return (j.match_score || 0) >= 5.0 && (j.ai_action || '').toLowerCase() !== 'skip'
}

const filterGroups = [
    { top: j => (j.match_score || 0) >= 7.5 },
    { junior: isJuniorJob },
    { backend: isBackendJob, devops: isDevopsJob, data: isDataJob },
    { tr: isTurkeyJob, eu: isEuropeJob },
    { ats: isAtsJob }
]
const filterKeys = filterGroups.flatMap(group => Object.keys(group))
const selectIds = { action:'action-filter', status:'status-filter', maxAgeHours:'age-filter', sort:'sort-select' }
const preferenceKey = 'job-hunter.filters.v1'

function restoreFilters() {
    try {
        const prefs = JSON.parse(localStorage.getItem(preferenceKey))
        if (!prefs) return
        STATE.categories = filterKeys.filter(key => Array.isArray(prefs.categories) && prefs.categories.includes(key))
        for (const key of ['companies', 'pinned']) {
            if (Array.isArray(prefs[key])) STATE[key] = [...new Set(prefs[key].filter(name => typeof name === 'string' && name))]
        }
        STATE.pinnedOnly = prefs.pinnedOnly === true
        if (typeof prefs.onlyRelevant === 'boolean') STATE.onlyRelevant = prefs.onlyRelevant
        for (const [key, id] of Object.entries(selectIds)) {
            if ([...document.getElementById(id).options].some(opt => opt.value === prefs[key])) STATE[key] = prefs[key]
        }
    } catch { /* Browser storage may be unavailable. */ }
}

function renderCompanies() {
    const chosen = new Set(STATE.companies)
    const favorites = new Set(STATE.pinned)
    document.getElementById('company-total').textContent = chosen.size ? '(' + chosen.size + ')' : ''
    document.getElementById('pinned-count').textContent = favorites.size
    document.getElementById('pinned-only').setAttribute('aria-pressed', String(STATE.pinnedOnly))
    if (!document.getElementById('company-picker').open) return
    const list = document.getElementById('company-list')
    const query = lowerText(document.getElementById('company-query').value).trim()
    const names = [...new Set([...STATE.rawJobs.map(j => j.company).filter(Boolean), ...chosen, ...favorites])]
        .filter(name => lowerText(name).includes(query)).sort((a,b) => a.localeCompare(b,'tr'))
    list.innerHTML = names.map(name => {
        const label = escapeHtml(name)
        return `<div class="j-flex"><button type="button" class="j-truncate" data-company="${label}" aria-pressed="${chosen.has(name)}" title="${label}"><span aria-hidden="true">${chosen.has(name) ? '✓' : '○'}</span><span class="j-truncate">${label}</span></button><button type="button" data-pin="${label}" aria-label="${label} şirketini takip et" aria-pressed="${favorites.has(name)}">${favorites.has(name) ? '★' : '☆'}</button></div>`
    }).join('') || 'Şirket bulunamadı'
}

function chooseCompany(name, pin = false) {
    const key = pin ? 'pinned' : 'companies'
    const previous = STATE[key]
    STATE[key] = previous.includes(name) ? previous.filter(n => n !== name) : [...previous, name]
    if (!pin || !STATE.pinned.length) STATE.pinnedOnly = false
    applyFilters()
}

function toggleCompanyMode() {
    if (!STATE.pinned.length) {
        document.getElementById('company-picker').open = true
        renderCompanies()
        return toast('Takip etmek için şirketin yanındaki yıldızı seç.')
    }
    STATE.companies = []
    STATE.pinnedOnly = !STATE.pinnedOnly
    applyFilters()
}

function applyRegionView(region) {
    clearTimeout(searchTimer)
    if (STATE.viewMode !== 'feed') setViewMode('feed')
    Object.assign(STATE,{categories:[region], companies:[], pinnedOnly:false, action:'', status:'new', queue:'',
        onlyRelevant:true, search:'', sort:'fresh_score', maxAgeHours:region === 'eu' ? '72' : '168'})
    document.getElementById('search-input').value = ''
    document.getElementById('company-query').value = ''
    applyFilters()
}

function clearCompanies() {
    STATE.companies = []
    STATE.pinnedOnly = false
    document.getElementById('company-query').value = ''
    applyFilters()
}

document.addEventListener('DOMContentLoaded', () => {
    document.getElementById('company-picker').addEventListener('toggle', renderCompanies)
    const box = document.getElementById('company-list')
    box.addEventListener('click', e => {
        const item = e.target.closest('button')
        if (!item) return
        const name = item.dataset.pin || item.dataset.company
        const scroll = box.scrollTop
        chooseCompany(name, Boolean(item.dataset.pin))
        box.scrollTop = scroll
        Array.from(box.querySelectorAll('button')).find(b => b.dataset.pin === item.dataset.pin && b.dataset.company === item.dataset.company)?.focus({preventScroll:true})
    })
})

function updateSourceRecency() {
    const line = document.getElementById('source-recency')
    const latest = new Map()
    for (const j of STATE.rawJobs) {
        const ts = parseValidDate(j.scraped_at)?.getTime()
        if (ts && ts > (latest.get(j.source) || 0)) latest.set(j.source,ts)
    }
    line.hidden = !latest.size
    if (line.hidden) return
    const last = Math.max(...latest.values())
    const age = Math.max(0, Date.now()-last)/3600000
    line.dataset.stale = String(age >= 72)
    line.textContent = 'Son eklenen kayıt · ' + formatRelativeAge(age) + (age >= 72 ? ' · Son taramayı kontrol et' : '')
    line.title = [...latest].map(([name,t]) => name + ' · ' + new Date(t).toLocaleString('tr-TR')).join('\n')
}

function syncControls() {
    const board = STATE.viewMode === 'kanban'
    const status = STATE.status
    document.getElementById('queues').style.display = board ? 'none' : ''
    document.getElementById('queue').value = STATE.queue
    const { categories, onlyRelevant, action, maxAgeHours, sort } = STATE
    try {
        if (!board && !STATE.queue) localStorage.setItem(preferenceKey, JSON.stringify({ categories, onlyRelevant, action, status, maxAgeHours, sort, companies: STATE.companies, pinned: STATE.pinned, pinnedOnly: STATE.pinnedOnly }))
    } catch { /* Keep the filters usable for this session. */ }
    for (const [key, id] of Object.entries(selectIds)) document.getElementById(id).value = STATE[key]
    document.getElementById('relevance-btn').setAttribute('aria-pressed', String(onlyRelevant))
    document.querySelectorAll('[data-cat]').forEach(btn => btn.setAttribute('aria-pressed', String(categories.includes(btn.dataset.cat))))
    renderCompanies()
    const discovery = !board && !STATE.queue
    const count = categories.length + [STATE.companies.length, STATE.pinnedOnly, onlyRelevant !== discovery, STATE.status !== (discovery ? 'new' : ''), action, maxAgeHours, board && STATE.kanbanCity, board && STATE.kanbanMinScore].filter(Boolean).length
    document.getElementById('filter-indicator').textContent = count ? '(' + count + ')' : ''
    document.getElementById('view-title').textContent = board ? 'Takip panosu' : STATE.status === 'new' ? 'Yeni ilanlar' : 'İlanlar'
}

// OR within each group, AND across groups. Each count excludes its own group.
function filterByCategories(jobs) {
    const counts = Object.fromEntries(filterKeys.map(key => [key, 0]))
    const selected = filterGroups.map(group => STATE.categories.filter(key => Object.hasOwn(group, key)))
    const filtered = jobs.filter(job => {
        const matches = filterGroups.map(group => Object.keys(group).filter(key => group[key](job)))
        const failed = selected.map((keys,i) => keys.length && !keys.some(key => matches[i].includes(key)))
        const misses = failed.filter(Boolean).length
        if (misses > 1) return false
        matches.forEach((keys,i) => {
            if (!misses || failed[i]) keys.forEach(key => counts[key]++)
        })
        return misses === 0
    })
    for (const key of filterKeys) document.getElementById('count-' + key).textContent = counts[key]
    return filtered
}

// Category Classification Helpers
function isJuniorJob(j) {
    const t = lowerText(j.title)
    const d = (j.description || '').toLowerCase().slice(0, 1800)
    if (hasWord(t, ['director','manager','principal','senior','sr','head','lead','staff','kıdemli','müdür'])) return false
    const titleSignals = ['junior', 'graduate', 'new grad', 'entry level', 'entry-level', 'associate', 'trainee', 'yeni mezun', 'genç yetenek', 'mt programı', 'uzman yardımcısı', 'jr.', 'jr ', 'young graduate']
    if (titleSignals.some(s => s === 'graduate' ? hasWord(t, [s]) : t.includes(s))) return true
    const descSignals = ['0-2 years', '0-1 years', '0-2 yıl', '0-1 yıl', '1-2 years', 'new graduate', 'recent graduate', 'entry-level', 'entry level']
    return descSignals.some(s => d.includes(s))
}

const _wbCache = {}
function hasWord(text, words) {
    const key = words.join('|')
    let re = _wbCache[key]
    if (!re) {
        const alt = words.map(w => w.replace(/[.*+?^${}()|[\]\\\/]/g, '\\$&')).join('|')
        re = _wbCache[key] = new RegExp(`(?<![\\p{L}\\p{N}])(?:${alt})(?![\\p{L}\\p{N}])`, 'u')
    }
    return re.test(text)
}

function isBackendJob(j) {
    const t = lowerText(j.title)
    if (hasWord(t, ['frontend','front-end','front end','ui','ux','ios','android','mobile','qa','quality','test','testing','sales','mechanical','electrical','hardware','embedded','network','design','support','security','civil','product manager','business development'])) return false
    if (hasWord(t, ['backend','back-end','back end','fullstack','full-stack','full stack'])) return true
    if (isDevopsJob(j) || isDataJob(j)) return false
    return hasWord(t, ['software', 'developer', 'golang', 'go engineer', 'java', 'python', 'yazılım', 'geliştirici'])
}

function isDevopsJob(j) {
    const t = lowerText(j.title)
    return hasWord(t, ['devops', 'cloud', 'platform', 'sre', 'site reliability', 'infrastructure', 'kubernetes', 'ci/cd', 'system engineer', 'systems engineer', 'sysadmin'])
}

function isDataJob(j) {
    const t = lowerText(j.title)
    const rf = (j.role_family || '').toLowerCase()
    return hasWord(t, ['data', 'analyst', 'analytics', 'scientist', 'machine learning', 'ml', 'mlops', 'ai', 'artificial intelligence', 'veri', 'yapay zeka', 'analist', 'analisti', 'bi', 'business intelligence']) || rf === 'secondary'
}

function lowerText(value) {
    // English casing for technology names, Turkish dotted capital İ for locations.
    return (value || '').toLowerCase().replace(/\u0307/g, '')
}

function isTurkeyJob(j) {
    const loc = lowerText(j.location).trim()
    if (hasWord(loc, ['istanbul', 'turkey', 'türkiye', 'turkiye', 'tr', 'ankara', 'izmir', 'bursa', 'kocaeli', 'hatay', 'antalya', 'eskişehir', 'gebze'])) return true
    // Company and source are hints only when no explicit location is available.
    if (loc && !['remote', 'hybrid', 'uzaktan', 'hibrit'].includes(loc)) return false
    const src = lowerText(j.source)
    const comp = lowerText(j.company)
    return ['techcareer', 'coderspace', 'kariyer_net'].includes(src) ||
           ['peak games', 'trendyol', 'commencis', 'iyzico'].some(name => comp.includes(name))
}

function isEuropeJob(j) {
    const loc = lowerText(j.location)
    const src = (j.source || '').toLowerCase()
    if (isTurkeyJob(j)) return false
    return src === 'arbeitnow' || src === 'eurocontrol' || isGermanyLocation(loc) ||
           hasWord(loc, ['brussels', 'brussel', 'bruxelles', 'belgium', 'belgië', 'belgie', 'belgique', 'antwerp', 'antwerpen', 'ghent', 'gent', 'leuven', 'zaventem', 'mechelen', 'luxembourg', 'netherlands', 'amsterdam', 'rotterdam', 'eindhoven', 'utrecht', 'germany', 'deutschland', 'berlin', 'munich', 'münchen', 'hamburg', 'frankfurt', 'denmark', 'copenhagen', 'københavn', 'kobenhavn', 'aarhus', 'switzerland', 'zurich', 'zürich', 'geneva', 'london', 'united kingdom', 'uk', 'austria', 'vienna', 'dublin', 'ireland', 'stockholm', 'warsaw', 'paris', 'madrid', 'barcelona', 'lisbon', 'milan', 'helsinki', 'oslo', 'prague', 'cluj', 'europe', 'emea', 'nl', 'dk', 'ch'])
}

function isAtsJob(j) {
    const src = (j.source || '').toLowerCase()
    return src === 'lever' || src === 'greenhouse' || src === 'smartrecruiters' || src === 'ashby'
}

function toggleOnlyRelevant() {
    STATE.onlyRelevant = !STATE.onlyRelevant
    applyFilters()
}

// ── Filter Application ────────────────────────────────────────────
const viewFilters = {}
function defaultFilters(board) {
    return {
        categories: [], companies: [], pinnedOnly: false, search: '', action: '', maxAgeHours: '',
        onlyRelevant: !board, sort: 'fresh_score', status: board ? '' : 'new', queue: '', page: 1
    }
}

function setQueue(queue) {
    if (STATE.viewMode !== 'feed') setViewMode('feed')
    clearTimeout(searchTimer)
    Object.assign(STATE, defaultFilters(false))
    if (queue) Object.assign(STATE, {queue, status:'', onlyRelevant:false})
    document.getElementById('search-input').value = ''
    document.getElementById('company-query').value = ''
    applyFilters()
}

function queueJobs(jobs, queue, today = getTodayYMD()) {
    const end = new Date(Date.parse(today) + 7 * 86400000).toISOString().slice(0,10)
    return jobs.filter(j => {
        const closed = j.availability === 'closed' || Boolean(j.deadline && j.deadline < today)
        const active = !closed && j.status === 'new'
        switch (queue) {
            case 'daily': return active && j.ai_action === 'apply' && j.eligibility === 'clear' && Number.isFinite(j.match_score)
            case 'review': return active && j.eligibility !== 'blocked' && j.ai_action !== 'skip' &&
                (j.eligibility === 'review' || j.availability !== 'open' || j.ai_action === 'watch')
            case 'deadline': return active && j.deadline && j.deadline <= end
            case 'due': return j.status !== 'skipped' && j.status !== 'rejected' && j.follow_up_at && extractDateYMD(j.follow_up_at) && extractDateYMD(j.follow_up_at) <= today
            case 'manual': return j.source === 'manual'
            case 'closed': return closed
            default: return true
        }
    })
}

// Sadece kısa listede grupla. Her alternatif ayrı bir kayıt olarak açılabilir.
const dailyGroups = new Map()
function dailyShortlist(list) {
    const groups = new Map()
    const picks = []
    const ordered = [...list].sort((a,b) => Number(isEuropeJob(b)) - Number(isEuropeJob(a)) ||
        Number(b.availability === 'open') - Number(a.availability === 'open'))
    for (const j of ordered) {
        const key = [j.company, j.title, j.location].map(x => lowerText(x).trim().replace(/\s+/g, ' ')).join('\n')
        if (groups.has(key)) {
            dailyGroups.get(groups.get(key)).push(j)
        } else if (picks.length < 10) {
            groups.set(key, j.id)
            dailyGroups.set(j.id, [])
            picks.push(j)
        }
    }
    return picks
}

function similarPostings(j) {
    const other = dailyGroups.get(j.id)
    if (!other?.length) return ''
    const links = other.map(x => `<button class="j-link" onclick="openDetailModal('${safeJsId(x.id)}')">${escapeHtml(x.source)} · ${escapeHtml(x.title)}</button>`)
    return `<details class="text-xs text-slate-400"><summary>Benzer kayıtlar (${links.length})</summary>${links.join('<br>')}</details>`
}

function applyFilters(resetPage = true) {
    let list = queueJobs(STATE.rawJobs, STATE.queue)
    dailyGroups.clear()

    // 0. Only Relevant Filter (Hide noise: < 5.0 or action == skip, preserve user-triaged & explicit skip/skipped filters)
    if (STATE.onlyRelevant) {
        list = list.filter(passesRelevantFilter)
    }

    const employers = new Set(STATE.pinnedOnly ? STATE.pinned : STATE.companies)
    if (employers.size || STATE.pinnedOnly) list = list.filter(j => employers.has(j.company))

    // 2. Search Filter (title, company, location, source, skills, missing skills, description)
    if (STATE.search.trim()) {
        const q = lowerText(STATE.search).trim()
        list = list.filter(j => 
            lowerText(j.title).includes(q) ||
            lowerText(j.company).includes(q) ||
            lowerText(j.location).includes(q) ||
            lowerText(j.source).includes(q) ||
            (j.skill_overlap || []).some(s => lowerText(s).includes(q)) ||
            (j.missing_skills || []).some(s => lowerText(s).includes(q)) ||
            lowerText(j.description).includes(q)
        )
    }

    // 2b. Kanban City & Min-Score Quick Filters
    if (STATE.viewMode === 'kanban') {
        if (STATE.kanbanCity) {
            list = list.filter(j => matchesKanbanCity(j, STATE.kanbanCity))
        }
        if (STATE.kanbanMinScore > 0) {
            list = list.filter(j => (j.match_score || 0) >= STATE.kanbanMinScore)
        }
    }

    // 3. Action Filter
    if (STATE.action) {
        list = list.filter(j => (j.ai_action || '').toLowerCase() === STATE.action.toLowerCase())
    }

    // 4. Status Filter
    if (STATE.status) {
        list = list.filter(j => (j.status || 'new').toLowerCase() === STATE.status.toLowerCase())
    }

    // 4b. Age / Freshness Filter
    const maxAgeHours = Number(STATE.maxAgeHours) || 0
    if (maxAgeHours > 0) {
        const cutoffMs = Date.now() - (maxAgeHours * 3600000)
        list = list.filter(j => {
            const d = getEffectiveDate(j)
            return d !== null && d.getTime() >= cutoffMs
        })
    }

    list = filterByCategories(list)

    // 5. Sorting
    if (STATE.sort === 'score') {
        list.sort((a, b) => {
            const diff = (b.match_score || 0) - (a.match_score || 0)
            if (diff !== 0) return diff
            return (getEffectiveDate(b)?.getTime() || 0) - (getEffectiveDate(a)?.getTime() || 0)
        })
    } else if (STATE.sort === 'fresh_score') {
        const nowMs = Date.now()
        list.sort((a, b) => {
            const order = opportunityTier(a,nowMs) - opportunityTier(b,nowMs)
            if (order) return order
            const scoreA = (a.match_score || 0) + getFreshnessBoost(a, nowMs)
            const scoreB = (b.match_score || 0) + getFreshnessBoost(b, nowMs)
            if (scoreB !== scoreA) return scoreB - scoreA
            return (getEffectiveDate(b)?.getTime() || 0) - (getEffectiveDate(a)?.getTime() || 0)
        })
    } else if (STATE.sort === 'date') {
        list.sort((a, b) => {
            const timeDiff = (getEffectiveDate(b)?.getTime() || 0) - (getEffectiveDate(a)?.getTime() || 0)
            if (timeDiff !== 0) return timeDiff
            return (b.match_score || 0) - (a.match_score || 0)
        })
    }

    if (STATE.queue === 'daily') list = dailyShortlist(list)
    STATE.filteredJobs = list
    syncControls()
    const maxPage = Math.max(1, Math.ceil(list.length / STATE.limit))
    if (resetPage || STATE.page > maxPage) {
        STATE.page = 1
    }
    if (STATE.viewMode === 'kanban') {
        renderKanban()
    } else {
        renderJobs()
    }
}

// ── View Mode Switching ───────────────────────────────────────────
function setViewMode(mode) {
    if (mode === STATE.viewMode) return
    const board = mode === 'kanban'
    clearTimeout(searchTimer)
    const snapshot = Object.fromEntries(Object.keys(defaultFilters(board)).map(key => [key, STATE[key]]))
    viewFilters[STATE.viewMode] = snapshot
    Object.assign(STATE, viewFilters[mode] || defaultFilters(board))
    document.getElementById('search-input').value = STATE.search
    document.getElementById('company-query').value = ''
    STATE.viewMode = mode
    document.getElementById('btn-view-feed').setAttribute('aria-pressed', String(!board))
    document.getElementById('btn-view-kanban').setAttribute('aria-pressed', String(board))
    document.getElementById('kanban-container').classList.toggle('hidden', !board)
    document.getElementById('jobs-container').classList.toggle('hidden', board)
    document.getElementById('pagination').classList.toggle('hidden', board)
    applyFilters(false)
}

// ── Render Jobs Feed ──────────────────────────────────────────────
function renderJobs() {
    const container = document.getElementById('jobs-container')
    const countEl = document.getElementById('results-count')
    const total = STATE.filteredJobs.length

    countEl.textContent = total

    if (total === 0) {
        container.className = "col-span-2 text-center py-16 bg-dark-surface/30 rounded-2xl border border-dark-border"
        container.innerHTML = `
            <div class="text-sm font-semibold text-dark-textHeading mb-1">Eşleşen ilan bulunamadı</div>
            <p class="text-xs text-dark-textMuted max-w-sm mx-auto mb-4">Seçili kategoride veya arama filtresinde herhangi bir ilan yer almıyor.</p>
            <button onclick="resetFilters()" class="px-3 py-1.5 rounded-lg text-xs bg-dark-card border border-dark-border text-cyan-400 hover:border-cyan-400 transition">Filtreleri Sıfırla</button>
        `
        document.getElementById('pagination').innerHTML = ''
        return
    }

    container.className = "j-grid"

    const totalPages = Math.max(1, Math.ceil(total / STATE.limit))
    if (STATE.page > totalPages) STATE.page = totalPages

    const start = (STATE.page - 1) * STATE.limit
    const paginated = STATE.filteredJobs.slice(start, start + STATE.limit)

    container.innerHTML = paginated.map(j => renderJobCard(j)).join('')
    renderPagination(total)
}

// ── Single Job Card HTML ──────────────────────────────────────────
const companyPalette = [
    ['#c7bcff', '#30294b'], ['#9bd8e4', '#1d3642'],
    ['#f1c69c', '#3c2e26'], ['#abbff6', '#233252'], ['#a8dcca', '#1b3735']
]

function renderJobCard(j) {
    const id = safeJsId(j.id)
    const company = (j.company || '').trim() || 'Şirket belirtilmedi'
    const initial = [...company][0].toLocaleUpperCase('tr-TR')
    const [ink, bg] = companyPalette[initial.codePointAt(0) % companyPalette.length]
    const score = Number(j.match_score) || 0
    const scoreColor = score >= 7.5 ? '#69ddbd' : score >= 5 ? '#b6abff' : '#b6c0d3'
    const meta = SOURCE_META[j.source]?.label || j.source || ''
    const date = getEffectiveDate(j)
    const age = date ? (j.posted_at ? '' : 'Görüldü · ') + formatRelativeAge(Math.max(0, Date.now() - date.getTime()) / 3600000) : ''
    const tracking = renderTrackingBadges(j)
    const skills = (j.skill_overlap || []).slice(0, 4).map(s => `<span>${escapeHtml(s)}</span>`)
    if (j.missing_skills?.length) skills.push(`<span class="j-warn" title="${escapeHtml(j.missing_skills.join(', '))}">Eksik · ${escapeHtml(j.missing_skills.join(", "))}</span>`)
    const status = j.status || 'new'
    const newJob = status === 'new'
    const pending = pendingStatuses.has(j.id)
    const next = {new: 'applied', applied: 'interview', interview: 'offer'}[status]
    const action = {new: 'Başvurdum', applied: 'Mülakat', interview: 'Teklif'}[status]
    const flags = [...(j.red_flags || [])]
    if (date && Date.now() - date.getTime() > 14 * 86400000 && newJob) flags.push('İlanın hâlâ açık olduğunu kontrol et')
    return `
    <article class="j-card" id="card-${id}">
        <div class="j-flex j-card-head">
            <div class="j-company" style="color:${ink};background:${bg}" aria-hidden="true">${escapeHtml(initial)}</div>
            <button class="j-title" onclick="openDetailModal('${id}')" title="${escapeHtml(j.title)}">
                <strong>${escapeHtml(j.title)}</strong>
                <span class="j-truncate">${escapeHtml(company)}</span>
            </button>
            ${j.match_score == null ? '<span class="text-xs text-slate-400">Puansız</span>' : `<span class="j-score" style="color:${scoreColor};--score:${Math.min(100,Math.max(0,score*10))}%" title="Eşleşme skoru · 10 üzerinden ${score.toFixed(1)}" aria-label="Eşleşme skoru ${score.toFixed(1)} / 10">${score.toFixed(1)}</span>`}
        </div>
        <div class="j-flex j-meta">
            <svg class="j-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 10c0 6-8 12-8 12S4 16 4 10a8 8 0 0 1 16 0ZM15 10a3 3 0 1 1-6 0 3 3 0 1 1 6 0Z"/></svg>
            <span class="j-truncate" title="${escapeHtml(j.location)}">${escapeHtml(j.location || 'Belirtilmedi')}</span>
            ${meta ? `<span>·</span><span>${escapeHtml(meta)}</span>` : ''}
            ${age ? `<span>·</span><span style="white-space:nowrap" title="${escapeHtml(formatModalPostedText(j))}">${escapeHtml(age)}</span>` : ''}
        </div>
        ${postingSummary(j)}
        ${j.ai_reasoning ? `<p class="j-reason line-clamp-2">${escapeHtml(j.ai_reasoning)}</p>` : ''}
        ${skills.length ? `<div class="j-skills">${skills.join('')}</div>` : ''}
        ${flags.length ? `<div class="j-truncate text-xs text-amber-300" title="${escapeHtml(flags.join(' · '))}">Dikkat · ${escapeHtml(flags[0])}</div>` : ''}
        ${tracking ? `<div class="flex flex-wrap gap-1">${tracking}</div>` : ''}
        <footer class="j-flex j-actions">
            <span role="status" class="text-xs text-cyan-300 empty:sr-only">${pending ? 'Kaydediliyor…' : ''}</span>
            ${newJob ? `<select data-status-action ${pending ? 'disabled' : ''} class="j-select" style="width:68px" aria-label="İlanı geç" title="Sadece Alanım değil seçimi rol tercihlerini etkiler" onchange="const reason=this.value; this.selectedIndex=0; updateJobStatus('${id}', 'skipped', reason)">
                <option disabled selected value="none">Geç</option>
                <option value="">Sadece geç</option><option value="closed">İlan kapanmış</option>
                <option value="timing">Tarih uymuyor</option><option value="permit">Çalışma izni</option>
                <option value="seniority">Kıdem uymuyor</option><option value="role">Alanım değil</option>
            </select>` :
                `<select data-status-action ${pending ? 'disabled' : ''} class="j-select" aria-label="Durum" onchange="updateJobStatus('${id}',this.value)">
                    ${KANBAN_COLUMNS.map(c => `<option value="${c.id}" ${c.id === status ? 'selected' : ''}>${c.label}</option>`).join('')}
                </select>`}
            ${next ? `<button data-status-action ${pending ? 'disabled' : ''} class="j-btn" onclick="updateJobStatus('${id}', '${next}')"><svg class="j-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="m5 12 4 4 10-10"/></svg>${action}</button>` : ''}
            <button class="j-btn j-spacer" onclick="openDetailModal('${id}')">Detay</button>
            <a class="j-btn j-primary" href="${safeUrl(j.url)}" target="_blank" rel="noopener noreferrer">İlana git<svg class="j-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 18 18 6M7 6h11v11"/></svg></a>
        </footer>
        ${similarPostings(j)}
    </article>`
}

// ── Location Formatting ───────────────────────────────────────────
function isGermanyLocation(loc) {
    if (!loc) return false
    const l = loc.toLowerCase()
    const germanPlaces = [
        'berlin', 'munich', 'münchen', 'frankfurt', 'hamburg', 'cologne', 'köln',
        'stuttgart', 'düsseldorf', 'dusseldorf', 'leipzig', 'dresden', 'hannover',
        'nuremberg', 'nürnberg', 'dortmund', 'bremen', 'bonn', 'karlsruhe', 'aachen',
        'germany', 'deutschland'
    ]
    if (hasWord(l, germanPlaces)) return true
    if (/(?:,\s*us\b|united states|delaware)/.test(l)) return false
    return /(?:,\s*de(?:\s*$|\s*[;/|)])|\(\s*de\s*\)|^\s*de\s*$)/.test(l)
}

function formatLocationBadge(loc) {
    if (!loc) return 'Belirtilmemiş'
    const l = lowerText(loc)
    if (isTurkeyJob({ location: loc })) return `🇹🇷 ${loc}`
    if (l.includes('brussel') || l.includes('bruxelles') || l.includes('belgium') || hasWord(l, ['be'])) return `🇧🇪 ${loc}`
    if (l.includes('amsterdam') || l.includes('rotterdam') || l.includes('eindhoven') || l.includes('utrecht') || l.includes('netherlands') || hasWord(l, ['nl'])) return `🇳🇱 ${loc}`
    if (isGermanyLocation(l)) return `🇩🇪 ${loc}`
    if (l.includes('copenhagen') || l.includes('københavn') || l.includes('kobenhavn') || l.includes('aarhus') || l.includes('denmark') || hasWord(l, ['dk'])) return `🇩🇰 ${loc}`
    if (l.includes('zurich') || l.includes('zürich') || l.includes('geneva') || l.includes('zug') || l.includes('switzerland') || hasWord(l, ['ch'])) return `🇨🇭 ${loc}`
    if (l.includes('london') || l.includes('united kingdom') || hasWord(l, ['uk', 'gb'])) return `🇬🇧 ${loc}`
    if (l.includes('paris') || l.includes('france')) return `🇫🇷 ${loc}`
    if (l.includes('vienna') || l.includes('wien') || l.includes('austria')) return `🇦🇹 ${loc}`
    if (l.includes('dublin') || l.includes('ireland')) return `🇮🇪 ${loc}`
    if (l.includes('warsaw') || l.includes('poland')) return `🇵🇱 ${loc}`
    if (l.includes('cluj') || l.includes('romania')) return `🇷🇴 ${loc}`
    return loc
}

// ── Score Styling ─────────────────────────────────────────────────
function getScoreStyle(score) {
    if (score >= 8.0) return 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30'
    if (score >= 7.0) return 'bg-cyan-500/15 text-cyan-300 border-cyan-500/30'
    if (score >= 5.0) return 'bg-amber-500/15 text-amber-300 border-amber-500/30'
    return 'bg-rose-500/10 text-rose-400 border-rose-500/20'
}

// ── Status Badges ─────────────────────────────────────────────────
function getStatusBadge(status) {
    if (!status || status === 'new') return ''
    const map = {
        applied:   'bg-emerald-500/20 text-emerald-300 border-emerald-500/30',
        interview: 'bg-cyan-500/20 text-cyan-300 border-cyan-500/30',
        offer:     'bg-purple-500/20 text-purple-300 border-purple-500/30',
        rejected:  'bg-rose-500/20 text-rose-300 border-rose-500/30',
        skipped:   'bg-slate-700/40 text-slate-400 border-slate-600'
    }
    const labels = {
        applied: 'Başvuruldu', interview: 'Mülakat', offer: 'Teklif ', rejected: 'Red', skipped: 'Atlandı'
    }
    const cls = Object.prototype.hasOwnProperty.call(map, status) ? map[status] : 'bg-slate-700/40 text-slate-300 border-slate-600'
    const label = Object.prototype.hasOwnProperty.call(labels, status) ? labels[status] : escapeHtml(status)
    return `<span class="px-2 py-0.5 rounded text-[10px] font-bold border ${cls}">${label}</span>`
}

// ── Detail Modal Management ───────────────────────────────────────
let previousFocus = null
function setBackgroundInert(inert) {
    document.querySelectorAll('body > header, body > main').forEach(el => { el.inert = inert })
    document.body.style.overflow = inert ? 'hidden' : ''
}

function openDetailModal(id) {
    const j = STATE.rawJobs.find(x => x.id === id)
    if (!j) return
    STATE.selectedJob = j
    syncStatusPending(id)

    const meta = SOURCE_META[j.source] || { label: j.source, badge: 'bg-slate-700/30 text-slate-300 border-slate-600' }
    const score = j.match_score || 0
    const scoreColor = getScoreStyle(score)

    document.getElementById('modal-badges').innerHTML = `
        <span class="px-2 py-0.5 rounded text-[10px] font-bold border ${meta.badge}">${escapeHtml(meta.label)}</span>
        ${j.role_family ? `<span class="px-2 py-0.5 rounded text-[10px] font-medium bg-dark-card text-dark-text border border-dark-border">${escapeHtml(j.role_family)}</span>` : ''}
        ${getStatusBadge(j.status)}
    `

    document.getElementById('modal-title').textContent = j.title
    document.getElementById('modal-company').textContent = j.company
    document.getElementById('modal-location').textContent = formatLocationBadge(j.location)
    document.getElementById('modal-posted').textContent = formatModalPostedText(j)

    const modalSel = document.getElementById('modal-status-select')
    if (modalSel) modalSel.value = j.status || 'new'

    const savedBadge = document.getElementById('modal-tracking-saved-badge')
    if (savedBadge) savedBadge.classList.add('hidden')
    const saveBtn = document.getElementById('modal-save-tracking-btn')
    if (saveBtn) {
        saveBtn.disabled = false
        saveBtn.innerHTML = '<span>Takibi Kaydet</span>'
    }
    syncModalTrackingFields(j)

    const scoreEl = document.getElementById('modal-score')
    scoreEl.className = `text-center px-3 py-1.5 rounded-xl border font-mono font-bold text-base ${scoreColor}`
    scoreEl.innerHTML = j.match_score == null ? "Puansız" : `<div>${score.toFixed(1)}</div><div class="text-[9px] uppercase tracking-wider font-sans font-normal">AI Skor</div>`

    document.getElementById('modal-reasoning').textContent = j.ai_reasoning || 'AI gerekçesi henüz oluşturulmadı.'

    const bdCont = document.getElementById('modal-breakdown-container')
    const bdGrid = document.getElementById('modal-breakdown-grid')
    if (bdCont && bdGrid) {
        const b = j.score_breakdown
        const hasBreakdown = b && (b.tech_fit != null || b.seniority_fit != null || b.domain_fit != null || b.location_fit != null)
        if (hasBreakdown) {
            bdGrid.innerHTML = `
                <div class="p-2 rounded bg-dark-card border border-dark-border text-center">
                    <div class="text-[10px] text-dark-textMuted mb-0.5">Teknoloji</div>
                    <div class="font-mono font-bold text-cyan-300 text-xs">${Number(b.tech_fit || 0).toFixed(1)} / 5.0</div>
                </div>
                <div class="p-2 rounded bg-dark-card border border-dark-border text-center">
                    <div class="text-[10px] text-dark-textMuted mb-0.5">Kıdem & Rol</div>
                    <div class="font-mono font-bold text-emerald-300 text-xs">${Number(b.seniority_fit || 0).toFixed(1)} / 2.5</div>
                </div>
                <div class="p-2 rounded bg-dark-card border border-dark-border text-center">
                    <div class="text-[10px] text-dark-textMuted mb-0.5">Alan / Domain</div>
                    <div class="font-mono font-bold text-purple-300 text-xs">${Number(b.domain_fit || 0).toFixed(1)} / 1.5</div>
                </div>
                <div class="p-2 rounded bg-dark-card border border-dark-border text-center">
                    <div class="text-[10px] text-dark-textMuted mb-0.5">Lokasyon</div>
                    <div class="font-mono font-bold text-amber-300 text-xs">${Number(b.location_fit || 0).toFixed(1)} / 1.0</div>
                </div>
            `
            bdCont.classList.remove('hidden')
        } else {
            bdCont.classList.add('hidden')
            bdGrid.innerHTML = ''
        }
    }

    document.getElementById('modal-overlap').innerHTML = (j.skill_overlap || []).length
        ? j.skill_overlap.map(s => `<span class="px-2 py-0.5 rounded text-[10px] bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">✓ ${escapeHtml(s)}</span>`).join('')
        : '<span class="text-[11px] text-dark-textMuted italic">Eşleşen beceri yok</span>'

    document.getElementById('modal-missing').innerHTML = (j.missing_skills || []).length
        ? j.missing_skills.map(s => `<span class="px-2 py-0.5 rounded text-[10px] bg-amber-500/10 text-amber-300 border border-amber-500/20">${escapeHtml(s)}</span>`).join('')
        : '<span class="text-[11px] text-dark-textMuted italic">Eksik tespit edilmedi</span>'

    document.getElementById('modal-flags').innerHTML = (j.red_flags || []).length
        ? j.red_flags.map(s => `<span class="px-2 py-0.5 rounded text-[10px] bg-rose-500/10 text-rose-400 border border-rose-500/20">⚠ ${escapeHtml(s)}</span>`).join('')
        : '<span class="text-[11px] text-dark-textMuted italic">Kırmızı bayrak yok</span>'

    const descEl = document.getElementById('modal-desc')
    descEl.textContent = j.description || 'Detaylı ilan açıklaması bu kaynak tarafından sağlanmadı.'
    if ((j.description || '').length >= 2000) {
        API.getJob(j.id)
            .then(full => {
                if (full && full.description && STATE.selectedJob && STATE.selectedJob.id === j.id) {
                    descEl.textContent = full.description
                }
            })
            .catch(err => {
                console.warn('Tam ilan açıklaması alınamadı:', err)
                if (STATE.selectedJob && STATE.selectedJob.id === j.id) {
                    toast(`İlan detayı yüklenemedi: ${err.message}`, 'error')
                }
            })
    }

    document.getElementById('modal-apply-link').href = safeRawUrl(j.url)
    document.getElementById('modal-delete-btn').onclick = () => {
        deleteSingleJob(j.id)
        closeDetailModal()
    }

    modalSessionId++
    activeLoadingReqId = 0
    tailorReqSeq++
    interviewReqSeq++
    outreachReqSeq++
    trackingReqSeq++

    currentTailorData = null
    currentInterviewData = null
    currentOutreachData = null
    activeTailorTab = 'letter'
    resetTailorAndInterviewDOM()
    const tailorContainer = document.getElementById('modal-tailor-container')
    if (tailorContainer) tailorContainer.classList.add('hidden')
    
    const tailorBtn = document.getElementById('modal-tailor-btn')
    const tailorBtnText = document.getElementById('modal-tailor-btn-text')
    if (tailorBtn && tailorBtnText) {
        tailorBtn.disabled = false
        tailorBtnText.textContent = j.has_tailored ? 'Başvuru Kitini Göster (Hazır)' : 'ATS CV & Ön Yazı Üret'
        if (score >= 7.0 || j.has_tailored) {
            tailorBtn.className = 'px-4 py-2 rounded-lg text-xs font-bold bg-gradient-to-r from-cyan-500 to-indigo-500 hover:from-cyan-400 hover:to-indigo-400 text-black transition shadow-lg shadow-cyan-500/25 ring-2 ring-cyan-400/80 ring-offset-2 ring-offset-dark-surface flex items-center gap-1.5'
        } else {
            tailorBtn.className = 'px-4 py-2 rounded-lg text-xs font-bold bg-dark-card border border-dark-border text-dark-text hover:text-white hover:border-cyan-400/50 transition flex items-center gap-1.5'
        }
    }

    const interviewBtn = document.getElementById('modal-interview-btn')
    const interviewBtnText = document.getElementById('modal-interview-btn-text')
    if (interviewBtn && interviewBtnText) {
        interviewBtn.disabled = false
        interviewBtnText.textContent = j.has_interview_prep ? 'Mülakat Kiti (Hazır)' : 'Mülakat Kiti'
    }

    const outreachBtn = document.getElementById('modal-outreach-btn')
    const outreachBtnText = document.getElementById('modal-outreach-btn-text')
    if (outreachBtn && outreachBtnText) {
        outreachBtn.disabled = false
        outreachBtnText.textContent = j.has_cold_outreach ? 'Outreach Görüntüle' : 'Outreach'
    }

    if (j.own_words) {
        tailorBtn.disabled = true
        outreachBtn.disabled = true
        tailorBtnText.textContent = 'Kendi ifadelerinle yaz'
        outreachBtn.title = 'İşveren otomatik metne izin vermiyor'
    } else {
        outreachBtn.title = ''
    }
    previousFocus = document.activeElement
    document.getElementById('detail-modal').classList.remove('hidden')
    setBackgroundInert(true)
    document.getElementById('modal-title').focus({preventScroll:true})
    document.querySelectorAll('#detail-modal > div, #detail-modal > div > .overflow-y-auto').forEach(el => { el.scrollTop = 0 })

    renderPosting(j)
}

function resetTailorAndInterviewDOM() {
    const banner = document.getElementById('tailor-warning-banner')
    if (banner) banner.classList.add('hidden')
    const warnText = document.getElementById('tailor-warning-text')
    if (warnText) warnText.innerHTML = ''

    const strategyCard = document.getElementById('tailor-fit-strategy-card')
    if (strategyCard) strategyCard.classList.add('hidden')
    const strategyText = document.getElementById('tailor-fit-strategy-text')
    if (strategyText) strategyText.textContent = ''

    const loading = document.getElementById('tailor-loading')
    if (loading) loading.classList.add('hidden')

    const outreachBanner = document.getElementById('outreach-warning-banner')
    if (outreachBanner) outreachBanner.classList.add('hidden')
    const outreachWarnText = document.getElementById('outreach-warning-text')
    if (outreachWarnText) outreachWarnText.innerHTML = ''

    const idsToClearText = [
        'tailor-letter-text', 'tailor-cv-summary', 'interview-role-focus',
        'outreach-target-persona', 'outreach-key-hook', 'outreach-linkedin-note',
        'outreach-linkedin-dm', 'outreach-email-subject', 'outreach-email-body',
        'outreach-follow-up'
    ]
    idsToClearText.forEach(id => setFieldText(id, ''))
    updateOutreachNoteCounter('')
    const idsToClearHtml = [
        'tailor-cv-experience', 'tailor-cv-projects',
        'tailor-keywords-list', 'tailor-skills-list',
        'interview-technical-list', 'interview-behavioral-list', 'interview-reverse-list'
    ]
    idsToClearHtml.forEach(id => {
        const el = document.getElementById(id)
        if (el) el.innerHTML = ''
    })
}

function closeDetailModal() {
    document.getElementById('detail-modal').classList.add('hidden')
    setBackgroundInert(false)
    if (previousFocus?.isConnected) previousFocus.focus({preventScroll:true})
    else document.getElementById('search-input').focus({preventScroll:true})
    previousFocus = null
    modalSessionId++
    activeLoadingReqId = 0
    trackingReqSeq++
    STATE.selectedJob = null
    currentTailorData = null
    currentInterviewData = null
    currentOutreachData = null
}

// ── ATS Tailor, Cover Letter, Interview Prep & Outreach ────────────
let activeTailorTab = 'letter'
let currentTailorData = null
let currentInterviewData = null
let currentOutreachData = null
let copyFeedbackTimer = null
let modalSessionId = 0
let activeLoadingReqId = 0
let tailorReqSeq = 0
let interviewReqSeq = 0
let outreachReqSeq = 0
let trackingReqSeq = 0
let trackingSavedTimer = null
let marketSkillsReqSeq = 0

function isActiveModalJob(jobId, sessionId) {
    return Boolean(STATE.selectedJob && STATE.selectedJob.id === jobId && sessionId === modalSessionId)
}

function syncFitStrategyVisibility(tab) {
    const card = document.getElementById('tailor-fit-strategy-card')
    if (!card) return
    const isTailorTab = tab === 'letter' || tab === 'cv' || tab === 'keywords'
    const hasStrategy = Boolean(currentTailorData && (currentTailorData.fit_strategy || '').trim())
    if (isTailorTab && hasStrategy) {
        card.classList.remove('hidden')
    } else {
        card.classList.add('hidden')
    }
}

function refreshActiveKit() {
    if (activeTailorTab === 'interview') {
        generateInterviewPrep(true, true)
    } else if (activeTailorTab === 'outreach') {
        generateColdOutreach(true, true)
    } else {
        generateTailoredAssets(true, activeTailorTab || 'letter')
    }
}

function openInterviewPrepTab() {
    if (!STATE.selectedJob) return
    const container = document.getElementById('modal-tailor-container')
    if (container) container.classList.remove('hidden')
    if (currentInterviewData) {
        renderTabView('interview')
        container.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
    } else {
        generateInterviewPrep(false, true)
    }
}

function openOutreachTab() {
    if (!STATE.selectedJob) return
    const container = document.getElementById('modal-tailor-container')
    if (container) container.classList.remove('hidden')
    if (currentOutreachData) {
        renderTabView('outreach')
        container.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
    } else {
        generateColdOutreach(false, true)
    }
}

async function generateTailoredAssets(force = false, targetTab = 'letter') {
    if (!STATE.selectedJob) return
    if (STATE.selectedJob.own_words) return toast('İşveren kendi ifadelerini kullanmanı istiyor.')
    const jobId = STATE.selectedJob.id
    const sessionId = modalSessionId
    const reqSeq = ++tailorReqSeq
    const myLoadingId = ++activeLoadingReqId
    const container = document.getElementById('modal-tailor-container')
    const loading = document.getElementById('tailor-loading')
    const loadingTitle = document.getElementById('tailor-loading-title')
    const loadingDesc = document.getElementById('tailor-loading-desc')
    const strategyCard = document.getElementById('tailor-fit-strategy-card')
    const contentLetter = document.getElementById('tailor-content-letter')
    const contentCv = document.getElementById('tailor-content-cv')
    const contentKw = document.getElementById('tailor-content-keywords')
    const contentInt = document.getElementById('tailor-content-interview')
    const contentOutreach = document.getElementById('tailor-content-outreach')
    const btn = document.getElementById('modal-tailor-btn')
    const btnText = document.getElementById('modal-tailor-btn-text')

    try {
        container.classList.remove('hidden')
        loading.classList.remove('hidden')
        if (strategyCard) strategyCard.classList.add('hidden')
        if (loadingTitle) loadingTitle.textContent = 'AI ATS Optimizasyonu Yapıyor...'
        if (loadingDesc) loadingDesc.textContent = 'İlanın açıklaması ve Master CV profiliniz taranıyor; nokta atışı Cover Letter ve CV başarı maddeleri hazırlanıyor.'
        contentLetter.classList.add('hidden')
        contentCv.classList.add('hidden')
        contentKw.classList.add('hidden')
        if (contentInt) contentInt.classList.add('hidden')
        if (contentOutreach) contentOutreach.classList.add('hidden')
        if (btn) btn.disabled = true
        if (btnText) btnText.textContent = 'Üretiliyor...'

        container.scrollIntoView({ behavior: 'smooth', block: 'nearest' })

        const data = await API.tailorJob(jobId, force)
        if (!isActiveModalJob(jobId, sessionId) || reqSeq !== tailorReqSeq) return
        currentTailorData = data

        STATE.selectedJob.has_tailored = true
        const rawItem = STATE.rawJobs.find(x => x.id === jobId)
        if (rawItem) rawItem.has_tailored = true
        const filtItem = STATE.filteredJobs.find(x => x.id === jobId)
        if (filtItem) filtItem.has_tailored = true
        refreshJobCardInView(jobId)

        renderTailoredData(data)
        const tabToOpen = (targetTab && targetTab !== 'interview' && targetTab !== 'outreach') ? targetTab : 'letter'
        if (myLoadingId === activeLoadingReqId) {
            renderTabView(tabToOpen)
        }

        if (!data.cached || force) {
            toast('ATS CV & Ön Yazı başarıyla üretildi!', 'success')
        }
    } catch (err) {
        console.error('Tailor error:', err)
        if (!isActiveModalJob(jobId, sessionId) || reqSeq !== tailorReqSeq) return
        toast(`Üretim başarısız: ${err.message}`, 'error')
        if (myLoadingId === activeLoadingReqId) {
            if (currentInterviewData) renderTabView('interview')
            else if (currentOutreachData) renderTabView('outreach')
            else container.classList.add('hidden')
        }
    } finally {
        if (!isActiveModalJob(jobId, sessionId)) return
        if (myLoadingId === activeLoadingReqId) {
            loading.classList.add('hidden')
        }
        if (reqSeq === tailorReqSeq) {
            if (btn) btn.disabled = false
            if (btnText) btnText.textContent = STATE.selectedJob.has_tailored ? 'Başvuru Kitini Göster (Hazır)' : 'ATS CV & Ön Yazı Üret'
        }
    }
}

async function generateInterviewPrep(force = false, switchAfter = true) {
    if (!STATE.selectedJob) return
    const jobId = STATE.selectedJob.id
    const sessionId = modalSessionId
    const reqSeq = ++interviewReqSeq
    const myLoadingId = switchAfter ? ++activeLoadingReqId : 0
    const container = document.getElementById('modal-tailor-container')
    const loading = document.getElementById('tailor-loading')
    const loadingTitle = document.getElementById('tailor-loading-title')
    const loadingDesc = document.getElementById('tailor-loading-desc')
    const strategyCard = document.getElementById('tailor-fit-strategy-card')
    const contentLetter = document.getElementById('tailor-content-letter')
    const contentCv = document.getElementById('tailor-content-cv')
    const contentKw = document.getElementById('tailor-content-keywords')
    const contentInt = document.getElementById('tailor-content-interview')
    const contentOutreach = document.getElementById('tailor-content-outreach')
    const intBtn = document.getElementById('modal-interview-btn')
    const intBtnText = document.getElementById('modal-interview-btn-text')

    try {
        container.classList.remove('hidden')
        if (switchAfter) {
            loading.classList.remove('hidden')
            if (strategyCard) strategyCard.classList.add('hidden')
            if (loadingTitle) loadingTitle.textContent = 'AI Mülakat Hazırlık Kitini Hazırlıyor...'
            if (loadingDesc) loadingDesc.textContent = 'Şirketin teknoloji yığını ve projelerinize özel 3 Teknik + 2 STAR Mülakat Sorusu ve Cevap Rehberi kurgulanıyor.'
            contentLetter.classList.add('hidden')
            contentCv.classList.add('hidden')
            contentKw.classList.add('hidden')
            if (contentInt) contentInt.classList.add('hidden')
            if (contentOutreach) contentOutreach.classList.add('hidden')
            container.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
        }
        if (intBtn) intBtn.disabled = true
        if (intBtnText) intBtnText.textContent = 'Hazırlanıyor...'

        const data = await API.interviewPrep(jobId, force)
        if (!isActiveModalJob(jobId, sessionId) || reqSeq !== interviewReqSeq) return
        currentInterviewData = data

        STATE.selectedJob.has_interview_prep = true
        const rawItem = STATE.rawJobs.find(x => x.id === jobId)
        if (rawItem) rawItem.has_interview_prep = true
        const filtItem = STATE.filteredJobs.find(x => x.id === jobId)
        if (filtItem) filtItem.has_interview_prep = true
        refreshJobCardInView(jobId)

        renderInterviewPrepData(data)
        if (switchAfter && myLoadingId === activeLoadingReqId) {
            renderTabView('interview')
        }

        if (!data.cached || force) {
            toast('Mülakat Hazırlık Kiti başarıyla üretildi!', 'success')
        }
    } catch (err) {
        console.error('Interview prep error:', err)
        if (!isActiveModalJob(jobId, sessionId) || reqSeq !== interviewReqSeq) return
        toast(`Mülakat kiti üretilemedi: ${err.message}`, 'error')
        if (switchAfter && myLoadingId === activeLoadingReqId) {
            if (currentTailorData) renderTabView('letter')
            else if (currentOutreachData) renderTabView('outreach')
            else container.classList.add('hidden')
        }
    } finally {
        if (!isActiveModalJob(jobId, sessionId)) return
        if (myLoadingId && myLoadingId === activeLoadingReqId) {
            loading.classList.add('hidden')
        }
        if (reqSeq === interviewReqSeq) {
            if (intBtn) intBtn.disabled = false
            if (intBtnText) intBtnText.textContent = STATE.selectedJob.has_interview_prep ? 'Mülakat Kiti (Hazır)' : 'Mülakat Kiti'
        }
    }
}

async function generateColdOutreach(force = false, switchAfter = true) {
    if (!STATE.selectedJob) return
    if (STATE.selectedJob.own_words) return toast('İşveren kendi ifadelerini kullanmanı istiyor.')
    const jobId = STATE.selectedJob.id
    const sessionId = modalSessionId
    const reqSeq = ++outreachReqSeq
    const myLoadingId = switchAfter ? ++activeLoadingReqId : 0
    const container = document.getElementById('modal-tailor-container')
    const loading = document.getElementById('tailor-loading')
    const loadingTitle = document.getElementById('tailor-loading-title')
    const loadingDesc = document.getElementById('tailor-loading-desc')
    const strategyCard = document.getElementById('tailor-fit-strategy-card')
    const contentLetter = document.getElementById('tailor-content-letter')
    const contentCv = document.getElementById('tailor-content-cv')
    const contentKw = document.getElementById('tailor-content-keywords')
    const contentInt = document.getElementById('tailor-content-interview')
    const contentOutreach = document.getElementById('tailor-content-outreach')
    const outreachBtn = document.getElementById('modal-outreach-btn')
    const outreachBtnText = document.getElementById('modal-outreach-btn-text')
    const wasAlreadyGenerated = Boolean(STATE.selectedJob.has_cold_outreach)

    try {
        container.classList.remove('hidden')
        if (switchAfter) {
            loading.classList.remove('hidden')
            if (strategyCard) strategyCard.classList.add('hidden')
            if (loadingTitle) loadingTitle.textContent = 'AI Outreach Kitini Hazırlıyor...'
            if (loadingDesc) loadingDesc.textContent = 'Hedef karar verici profili, LinkedIn bağlantı notu, DM, Cold Email ve takip mesajı hazırlanıyor.'
            contentLetter.classList.add('hidden')
            contentCv.classList.add('hidden')
            contentKw.classList.add('hidden')
            if (contentInt) contentInt.classList.add('hidden')
            if (contentOutreach) contentOutreach.classList.add('hidden')
            container.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
        }
        if (outreachBtn) outreachBtn.disabled = true
        if (outreachBtnText) outreachBtnText.textContent = 'Hazırlanıyor...'

        const data = await API.outreachJob(jobId, force)
        if (!isActiveModalJob(jobId, sessionId) || reqSeq !== outreachReqSeq) return
        currentOutreachData = data

        const shouldPromoteDrafted = !wasAlreadyGenerated || force || !(data && data.cached)
        const syncOutreachTarget = (target) => {
            if (!target) return
            target.has_cold_outreach = true
            if (data && data.outreach_status) {
                target.outreach_status = data.outreach_status
            } else if (shouldPromoteDrafted && (!target.outreach_status || target.outreach_status === 'none')) {
                target.outreach_status = 'drafted'
            }
        }
        syncOutreachTarget(STATE.selectedJob)
        syncOutreachTarget(STATE.rawJobs.find(x => x.id === jobId))
        syncOutreachTarget(STATE.filteredJobs.find(x => x.id === jobId))

        const outreachSel = document.getElementById('modal-outreach-status')
        if (outreachSel && STATE.selectedJob.outreach_status && (!outreachSel.value || outreachSel.value === 'none')) {
            outreachSel.value = STATE.selectedJob.outreach_status
        }
        refreshJobCardInView(jobId)

        renderOutreachData(data)
        if (switchAfter && myLoadingId === activeLoadingReqId) {
            renderTabView('outreach')
        }

        if (!data.cached || force) {
            toast('Outreach kiti başarıyla üretildi!', 'success')
        }
    } catch (err) {
        console.error('Outreach error:', err)
        if (!isActiveModalJob(jobId, sessionId) || reqSeq !== outreachReqSeq) return
        toast(`Outreach üretilemedi: ${err.message}`, 'error')
        if (switchAfter && myLoadingId === activeLoadingReqId) {
            if (currentTailorData) renderTabView('letter')
            else if (currentInterviewData) renderTabView('interview')
            else container.classList.add('hidden')
        }
    } finally {
        if (!isActiveModalJob(jobId, sessionId)) return
        if (myLoadingId && myLoadingId === activeLoadingReqId) {
            loading.classList.add('hidden')
        }
        if (reqSeq === outreachReqSeq) {
            if (outreachBtn) outreachBtn.disabled = false
            if (outreachBtnText) outreachBtnText.textContent = STATE.selectedJob.has_cold_outreach ? 'Outreach Görüntüle' : 'Outreach'
        }
    }
}

function renderTailoredData(data) {
    const banner = document.getElementById('tailor-warning-banner')
    const warnText = document.getElementById('tailor-warning-text')
    if (banner && warnText) {
        if (data.warnings && data.warnings.length > 0) {
            warnText.innerHTML = data.warnings.map(w => `<div>• ${escapeHtml(w)}</div>`).join('')
            banner.classList.remove('hidden')
        } else {
            banner.classList.add('hidden')
            warnText.innerHTML = ''
        }
    }

    const strategyCard = document.getElementById('tailor-fit-strategy-card')
    const strategyText = document.getElementById('tailor-fit-strategy-text')
    if (strategyCard && strategyText) {
        const strategy = (data.fit_strategy || '').trim()
        strategyText.textContent = strategy
        if (!strategy) {
            strategyCard.classList.add('hidden')
        } else {
            syncFitStrategyVisibility(activeTailorTab)
        }
    }

    setFieldText('tailor-letter-text', data.cover_letter || 'Ön yazı oluşturulamadı.')
    setFieldText('tailor-cv-summary', data.tailored_summary || 'Özet oluşturulamadı.')

    const expEl = document.getElementById('tailor-cv-experience')
    expEl.innerHTML = (data.tailored_experience_bullets || []).map(b => `
        <li class="pl-1">${escapeHtml(b)}</li>
    `).join('')

    const projEl = document.getElementById('tailor-cv-projects')
    projEl.innerHTML = (data.tailored_project_bullets || []).map(b => `
        <li class="pl-1">${escapeHtml(b)}</li>
    `).join('')

    const kwEl = document.getElementById('tailor-keywords-list')
    kwEl.innerHTML = (data.ats_keywords || []).map(k => {
        const isGap = /\(gap|\beksik\b/i.test(k)
        const cls = isGap
            ? 'bg-rose-500/15 text-rose-300 border-rose-500/30'
            : 'bg-emerald-500/15 text-emerald-300 border-emerald-500/30'
        const icon = isGap ? '⚠' : '✓'
        return `<span class="px-2 py-0.5 rounded text-[11px] font-medium border ${cls}">${icon} ${escapeHtml(k)}</span>`
    }).join('')

    const skEl = document.getElementById('tailor-skills-list')
    skEl.innerHTML = (data.skills_highlight || []).map(s => `
        <span class="px-2 py-0.5 rounded text-[11px] font-bold bg-cyan-500/15 text-cyan-300 border border-cyan-500/30">${escapeHtml(s)}</span>
    `).join('')
}

function renderInterviewPrepData(data) {
    document.getElementById('interview-warnings').textContent = (data.warnings || []).join(' · ')
    document.getElementById('interview-role-focus').textContent = data.role_focus_summary || 'Rol odak özeti bulunamadı.'

    const techEl = document.getElementById('interview-technical-list')
    techEl.innerHTML = (data.technical_questions || []).map((q, idx) => `
        <div class="p-3.5 rounded-xl bg-black/40 border border-dark-border space-y-2">
            <div class="font-bold text-xs text-cyan-300 flex items-start gap-2">
                <span class="px-1.5 py-0.5 rounded bg-cyan-500/20 text-cyan-300 font-mono text-[10px]">T${idx + 1}</span>
                <span>${escapeHtml(q.question)}</span>
            </div>
            <div class="text-[11px] text-amber-300/90 bg-amber-500/10 border border-amber-500/20 rounded-lg px-2.5 py-1.5">
                <span class="font-semibold">Neden Soruyorlar:</span> ${escapeHtml(q.why_they_ask)}
            </div>
            <div class="text-xs text-slate-200 leading-relaxed pl-1">
                <span class="font-semibold text-emerald-400">Cevap Stratejin:</span> ${escapeHtml(q.answer_strategy)}
            </div>
        </div>
    `).join('')

    const behEl = document.getElementById('interview-behavioral-list')
    behEl.innerHTML = (data.behavioral_questions || []).map((b, idx) => `
        <div class="p-3.5 rounded-xl bg-black/40 border border-dark-border space-y-2">
            <div class="font-bold text-xs text-emerald-300 flex items-start gap-2">
                <span class="px-1.5 py-0.5 rounded bg-emerald-500/20 text-emerald-300 font-mono text-[10px]">STAR ${idx + 1}</span>
                <span>${escapeHtml(b.question)}</span>
            </div>
            <div class="text-xs text-slate-200 leading-relaxed pl-1">
                <span class="font-semibold text-purple-300">Hikaye Kurgusu (STAR):</span> ${escapeHtml(b.star_story_guide)}
            </div>
        </div>
    `).join('')

    const revEl = document.getElementById('interview-reverse-list')
    revEl.innerHTML = (data.questions_to_ask || []).map(r => `
        <li class="pl-1">${escapeHtml(r)}</li>
    `).join('')
}

function renderOutreachData(data) {
    const banner = document.getElementById('outreach-warning-banner')
    const warnText = document.getElementById('outreach-warning-text')
    if (banner && warnText) {
        if (data.warnings && data.warnings.length > 0) {
            warnText.innerHTML = data.warnings.map(w => `<div>• ${escapeHtml(w)}</div>`).join('')
            banner.classList.remove('hidden')
        } else {
            banner.classList.add('hidden')
            warnText.innerHTML = ''
        }
    }

    const personaEl = document.getElementById('outreach-target-persona')
    if (personaEl) personaEl.textContent = data.target_persona || 'Belirtilmedi.'

    const hookEl = document.getElementById('outreach-key-hook')
    if (hookEl) hookEl.textContent = data.key_hook || 'Belirtilmedi.'

    const noteText = data.linkedin_note || ''
    setFieldText('outreach-linkedin-note', noteText)
    updateOutreachNoteCounter(noteText)

    setFieldText('outreach-linkedin-dm', data.linkedin_dm || '')
    setFieldText('outreach-email-subject', data.cold_email_subject || '')
    setFieldText('outreach-email-body', data.cold_email_body || '')
    setFieldText('outreach-follow-up', data.follow_up_message || '')
}

function switchTailorTab(tab) {
    if (tab === 'interview' && !currentInterviewData) {
        generateInterviewPrep(false, true)
        return
    }
    if (tab === 'outreach' && !currentOutreachData) {
        generateColdOutreach(false, true)
        return
    }
    if (tab !== 'interview' && tab !== 'outreach' && !currentTailorData) {
        generateTailoredAssets(false, tab)
        return
    }
    renderTabView(tab)
}

function getCopyLabelForTab(tab) {
    if (tab === 'letter') return 'Ön Yazıyı Kopyala'
    if (tab === 'cv') return 'CV Maddelerini Kopyala'
    if (tab === 'interview') return 'Mülakat Kitini Kopyala'
    if (tab === 'outreach') return 'Outreach Kitini Kopyala'
    return 'Kelimeleri Kopyala'
}

function renderTabView(tab) {
    activeTailorTab = tab
    const tabs = ['letter', 'cv', 'keywords', 'interview', 'outreach']
    tabs.forEach(t => {
        const btn = document.getElementById(`tab-btn-${t}`)
        const content = document.getElementById(`tailor-content-${t}`)
        if (btn && content) {
            if (t === tab) {
                if (t === 'interview') {
                    btn.className = 'px-3 py-1.5 rounded-lg font-semibold bg-purple-500/25 text-purple-300 border border-purple-500/50 transition whitespace-nowrap flex items-center gap-1'
                } else if (t === 'outreach') {
                    btn.className = 'px-3 py-1.5 rounded-lg font-semibold bg-emerald-500/25 text-emerald-300 border border-emerald-500/50 transition whitespace-nowrap flex items-center gap-1'
                } else {
                    btn.className = 'px-3 py-1.5 rounded-lg font-semibold bg-cyan-500/20 text-cyan-300 border border-cyan-500/40 transition whitespace-nowrap'
                }
                content.classList.remove('hidden')
            } else {
                btn.className = 'px-3 py-1.5 rounded-lg font-medium text-dark-textMuted hover:text-dark-text transition whitespace-nowrap flex items-center gap-1'
                content.classList.add('hidden')
            }
        }
    })

    const cacheBadge = document.getElementById('tailor-cache-badge')
    if (cacheBadge) {
        let isCached = false
        if (tab === 'interview') isCached = !!(currentInterviewData && currentInterviewData.cached)
        else if (tab === 'outreach') isCached = !!(currentOutreachData && currentOutreachData.cached)
        else isCached = !!(currentTailorData && currentTailorData.cached)

        if (isCached) cacheBadge.classList.remove('hidden')
        else cacheBadge.classList.add('hidden')
    }

    const copyLabel = document.getElementById('tailor-copy-label')
    if (copyLabel) {
        copyLabel.textContent = getCopyLabelForTab(tab)
    }

    syncFitStrategyVisibility(tab)
}

async function copyActiveTailorTab() {
    let textToCopy = ''

    if (activeTailorTab === 'interview') {
        if (!currentInterviewData) return
        const techText = (currentInterviewData.technical_questions || []).map((q, i) =>
            `[T${i + 1}] ${q.question}\n• Neden Soruyorlar: ${q.why_they_ask}\n• Cevap Stratejisi: ${q.answer_strategy}`
        ).join('\n\n')
        const starText = (currentInterviewData.behavioral_questions || []).map((b, i) =>
            `[STAR ${i + 1}] ${b.question}\n• STAR Rehberi: ${b.star_story_guide}`
        ).join('\n\n')
        const revText = (currentInterviewData.questions_to_ask || []).map(r => `• ${r}`).join('\n')

        textToCopy = `MÜLAKAT & ROL ODAK ÖZETİ:\n${currentInterviewData.role_focus_summary || ''}\n\n` +
                     `3 TEKNİK MÜLAKAT SORUSU & CEVAP REHBERİ:\n${techText}\n\n` +
                     `2 DAVRANIŞSAL (STAR) SORU REHBERİ:\n${starText}\n\n` +
                     `MÜLAKATÇIYA SORULACAK SORULAR:\n${revText}`
    } else if (activeTailorTab === 'outreach') {
        const persona = getFieldText('outreach-target-persona') || (currentOutreachData && currentOutreachData.target_persona) || ''
        const hook = getFieldText('outreach-key-hook') || (currentOutreachData && currentOutreachData.key_hook) || ''
        const noteEl = document.getElementById('outreach-linkedin-note')
        const dmEl = document.getElementById('outreach-linkedin-dm')
        const bodyEl = document.getElementById('outreach-email-body')
        const fuEl = document.getElementById('outreach-follow-up')
        const noteVal = noteEl ? noteEl.value : ((currentOutreachData && currentOutreachData.linkedin_note) || '')
        const dmVal = dmEl ? dmEl.value : ((currentOutreachData && currentOutreachData.linkedin_dm) || '')
        const subjVal = getFieldText('outreach-email-subject') || (currentOutreachData && currentOutreachData.cold_email_subject) || ''
        const bodyVal = bodyEl ? bodyEl.value : ((currentOutreachData && currentOutreachData.cold_email_body) || '')
        const fuVal = fuEl ? fuEl.value : ((currentOutreachData && currentOutreachData.follow_up_message) || '')
        if (!currentOutreachData && !noteVal && !dmVal && !bodyVal && !fuVal) return

        textToCopy = `TARGET PERSONA:\n${persona}\n\n` +
                     `KEY HOOK:\n${hook}\n\n` +
                     `LINKEDIN CONNECTION NOTE:\n${noteVal}\n\n` +
                     `LINKEDIN DM:\n${dmVal}\n\n` +
                     `COLD EMAIL:\nSubject: ${subjVal}\n\n${bodyVal}\n\n` +
                     `FOLLOW-UP MESSAGE:\n${fuVal}`
    } else {
        if (!currentTailorData) return
        if (activeTailorTab === 'letter') {
            const letterEl = document.getElementById('tailor-letter-text')
            textToCopy = letterEl ? letterEl.value : (currentTailorData.cover_letter || '')
        } else if (activeTailorTab === 'cv') {
            textToCopy = `TARGETED PROFESSIONAL SUMMARY:\n${currentTailorData.tailored_summary || ''}\n\n` +
                         `EXPERIENCE BULLETS:\n${(currentTailorData.tailored_experience_bullets || []).map(b => '• ' + b).join('\n')}\n\n` +
                         `KEY PROJECT BULLETS:\n${(currentTailorData.tailored_project_bullets || []).map(b => '• ' + b).join('\n')}`
        } else {
            textToCopy = `ATS KEYWORDS:\n${(currentTailorData.ats_keywords || []).join(', ')}\n\n` +
                         `RECOMMENDED SKILLS HIGHLIGHT:\n${(currentTailorData.skills_highlight || []).join(', ')}`
        }
    }

    try {
        await navigator.clipboard.writeText(textToCopy)
        const copyBtn = document.getElementById('tailor-copy-active-btn')
        const copyLabel = document.getElementById('tailor-copy-label')
        if (copyFeedbackTimer) clearTimeout(copyFeedbackTimer)

        if (copyLabel) copyLabel.textContent = 'Kopyalandı!'
        copyBtn.classList.replace('bg-cyan-500/20', 'bg-emerald-500/20')
        copyBtn.classList.replace('text-cyan-300', 'text-emerald-300')
        copyBtn.classList.replace('border-cyan-500/30', 'border-emerald-500/40')

        toast('Metin panoya kopyalandı!', 'success')

        copyFeedbackTimer = setTimeout(() => {
            const lbl = document.getElementById('tailor-copy-label')
            if (lbl) lbl.textContent = getCopyLabelForTab(activeTailorTab)
            copyBtn.classList.replace('bg-emerald-500/20', 'bg-cyan-500/20')
            copyBtn.classList.replace('text-emerald-300', 'text-cyan-300')
            copyBtn.classList.replace('border-emerald-500/40', 'border-cyan-500/30')
        }, 2000)
    } catch (err) {
        console.error('Clipboard error:', err)
        toast('Panoya kopyalanamadı, lütfen metni seçip kopyalayın', 'error')
    }
}

async function copyOutreachField(field, btnEl) {
    let text = ''
    if (field === 'note') {
        const el = document.getElementById('outreach-linkedin-note')
        text = el ? el.value : ((currentOutreachData && currentOutreachData.linkedin_note) || '')
    } else if (field === 'dm') {
        const el = document.getElementById('outreach-linkedin-dm')
        text = el ? el.value : ((currentOutreachData && currentOutreachData.linkedin_dm) || '')
    } else if (field === 'email') {
        const subj = getFieldText('outreach-email-subject') || (currentOutreachData && currentOutreachData.cold_email_subject) || ''
        const bodyEl = document.getElementById('outreach-email-body')
        const body = bodyEl ? bodyEl.value : ((currentOutreachData && currentOutreachData.cold_email_body) || '')
        text = subj && body ? `Subject: ${subj}\n\n${body}` : (body || subj)
    } else if (field === 'followup') {
        const el = document.getElementById('outreach-follow-up')
        text = el ? el.value : ((currentOutreachData && currentOutreachData.follow_up_message) || '')
    }

    if (!text.trim()) {
        toast('Kopyalanacak içerik bulunamadı', 'error')
        return
    }

    try {
        await navigator.clipboard.writeText(text)
        if (btnEl) {
            const orig = btnEl.textContent
            btnEl.textContent = '✓ Kopyalandı'
            setTimeout(() => { btnEl.textContent = orig }, 1500)
        }
        toast('Metin panoya kopyalandı!', 'success')
    } catch (err) {
        console.error('Clipboard error:', err)
        toast('Panoya kopyalanamadı, lütfen metni seçip kopyalayın', 'error')
    }
}

document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
        if (STATE.selectedJob) closeDetailModal()
        else if (!document.getElementById('confirm-modal').classList.contains('hidden')) closeClearModal()
    }
})

// ── Single Job Deletion ───────────────────────────────────────────
async function deleteSingleJob(id) {
    if (pendingStatuses.has(id)) return
    pendingStatuses.add(id)
    const safeId = safeJsId(id)
    const card = document.getElementById(`card-${safeId}`) || document.getElementById(`kanban-card-${safeId}`)
    try {
        if (card) {
            card.style.opacity = '0.4'
            card.style.transform = 'scale(0.98)'
        }

        await API.deleteJob(id)
        jobsRevision++
        
        STATE.rawJobs = STATE.rawJobs.filter(x => x.id !== id)
        STATE.filteredJobs = STATE.filteredJobs.filter(x => x.id !== id)
        recomputeStatsFromRawJobs()
        updateStatsNavbar()
        applyFilters(false)
        toast('İlan başarıyla silindi', 'success')
    } catch (err) {
        console.error('Silme başarısız:', err)
        if (card) {
            card.style.opacity = ''
            card.style.transform = ''
        }
        toast(`İlan silinemedi: ${err.message}`, 'error')
        load(false)
    } finally {
        pendingStatuses.delete(id)
    }
}

// ── Clear All Modal Management ────────────────────────────────────
function openClearModal() {
    document.getElementById('confirm-modal').classList.remove('hidden')
    setBackgroundInert(true)
    document.querySelector('#confirm-modal button').focus()
}

function closeClearModal() {
    document.getElementById('confirm-modal').classList.add('hidden')
    setBackgroundInert(false)
    document.querySelector('#job-menu summary').focus()
}

async function executeClearAll() {
    try {
        closeClearModal()
        await API.clearAll()
        jobsRevision++
        if (STATE.selectedJob) closeDetailModal()
        const revision = jobsRevision
        const page = await API.getJobs()
        if (revision !== jobsRevision) return
        STATE.rawJobs = page.jobs
        recomputeStatsFromRawJobs()
        updateStatsNavbar()
        applyFilters()
        toast('Takipsiz yeni ilanlar temizlendi', 'success')
    } catch (err) {
        console.error('Temizleme veya yenileme hatası:', err)
        toast(`Temizleme veya liste yenileme başarısız oldu: ${err.message}`, 'error')
    }
}

// ── Render Kanban Board ──────────────────────────────────────────
function renderKanban() {
    const kanbanColsEl = document.getElementById('kanban-columns')
    const countEl = document.getElementById('results-count')
    const total = STATE.filteredJobs.length
    countEl.textContent = total

    const columnsHtml = KANBAN_COLUMNS.map(col => {
        const colJobs = STATE.filteredJobs.filter(j => (j.status || 'new') === col.id)
        return `
        <div class="kanban-col bg-dark-surface/90 border border-dark-border rounded-2xl flex flex-col overflow-hidden shadow-xl"
             ondragover="onKanbanDragOver(event)"
             ondragleave="onKanbanDragLeave(event)"
             ondrop="onKanbanDrop(event, '${col.id}')"
             data-column-id="${col.id}">
            
            <div class="p-3 border-b border-dark-border flex items-center justify-between gap-2 bg-dark-card/60">
                <div class="flex items-center gap-2">
                    <span class="rounded-full w-2 h-2 ${col.color}" style="background:currentColor"></span>
                    <h3 class="font-bold text-xs text-dark-textHeading tracking-tight">${col.label}</h3>
                </div>
                <span class="px-2 py-0.5 rounded-full text-[11px] font-mono font-bold border ${col.color}">
                    ${colJobs.length}
                </span>
            </div>

            <div class="kanban-col-cards p-2.5 space-y-2.5 flex-1">
                ${colJobs.length === 0 ? `
                    <div class="h-32 flex flex-col items-center justify-center text-center p-3 border border-dashed border-dark-border/80 rounded-xl text-dark-textMuted text-xs">
                        <span>Bu aşamada ilan yok</span>
                    </div>
                ` : colJobs.map(j => renderKanbanCard(j)).join('')}
            </div>
        </div>
        `
    }).join('')

    kanbanColsEl.innerHTML = columnsHtml
}

// ── Kanban Single Card HTML ───────────────────────────────────────
function renderKanbanCard(j) {
    const meta = SOURCE_META[j.source] || { label: j.source, badge: 'bg-slate-700/30 text-slate-300 border-slate-600' }
    const score = j.match_score || 0
    const scoreColor = getScoreStyle(score)
    const locInfo = formatLocationBadge(j.location)
    const overlapTags = (j.skill_overlap || []).slice(0, 3)
    const safeId = safeJsId(j.id)
    const pending = pendingStatuses.has(j.id)
    const freshnessBadge = formatFreshnessBadge(j)
    const trackingBadges = renderTrackingBadges(j, true)

    return `
    <div id="kanban-card-${safeId}"
         class="kanban-card bg-dark-card border border-dark-border hover:border-cyan-500/50 rounded-xl p-3 space-y-2 relative shadow-md group"
         draggable="${!pending}"
         ondragstart="onKanbanDragStart(event, '${safeId}')"
         ondragend="onKanbanDragEnd(event)">
        
        <div class="flex items-center justify-between gap-1.5">
            <div class="flex items-center gap-1 flex-wrap min-w-0">
                <span class="text-[11px] text-dark-textMuted">${escapeHtml(meta.label)}</span>
                ${freshnessBadge}
            </div>
            <div class="flex items-center gap-1 px-2 py-0.5 rounded border font-mono font-bold text-[11px] flex-shrink-0 ${scoreColor}">
                <span>${j.match_score == null ? 'Puansız' : score.toFixed(1)}</span>
            </div>
        </div>

        ${postingSummary(j)}
        <div class="cursor-pointer" onclick="openDetailModal('${safeId}')">
            <div class="text-[11px] font-semibold text-cyan-400 truncate mb-0.5">${escapeHtml(j.company)}</div>
            <h4 class="text-xs font-bold text-dark-textHeading group-hover:text-cyan-300 transition line-clamp-2 leading-tight">${escapeHtml(j.title)}</h4>
        </div>

        <div class="text-[10px] text-dark-textMuted truncate">${escapeHtml(locInfo)}</div>

        ${trackingBadges ? `
        <div class="flex flex-wrap gap-1 pt-0.5">
            ${trackingBadges}
        </div>` : ''}

        ${overlapTags.length > 0 ? `
        <div class="flex flex-wrap gap-1 pt-0.5">
            ${overlapTags.map(s => `<span class="px-1.5 py-0.5 rounded text-[9px] font-medium bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">${escapeHtml(s)}</span>`).join('')}
        </div>` : ''}

        <div class="pt-2 border-t border-dark-border/80 flex items-center justify-between gap-1 mt-1 flex-wrap">
            <span role="status" class="text-xs text-cyan-300 empty:sr-only">${pending ? 'Kaydediliyor…' : ''}</span>
            <select data-status-action ${pending ? 'disabled' : ''} onchange="updateJobStatus('${safeId}', this.value)" onclick="event.stopPropagation()" class="text-[10px] px-1.5 py-1 rounded bg-dark-surface border border-dark-border text-dark-text focus:outline-none focus:border-cyan-400 max-w-[91px]">
                <option value="new" ${j.status === 'new' ? 'selected' : ''}>Yeni</option>
                <option value="applied" ${j.status === 'applied' ? 'selected' : ''}>Başvuruldu</option>
                <option value="interview" ${j.status === 'interview' ? 'selected' : ''}>Mülakat</option>
                <option value="offer" ${j.status === 'offer' ? 'selected' : ''}>Teklif</option>
                <option value="rejected" ${j.status === 'rejected' ? 'selected' : ''}>Red</option>
                <option value="skipped" ${j.status === 'skipped' ? 'selected' : ''}>Atla</option>
            </select>

            <div class="flex items-center gap-1">
                ${j.status === 'new' || !j.status ? `
                    <button data-status-action ${pending ? 'disabled' : ''} onclick="event.stopPropagation(); updateJobStatus('${safeId}', 'applied')" class="px-1.5 py-1 rounded text-[10px] font-bold bg-emerald-500/15 hover:bg-emerald-500/25 text-emerald-300 border border-emerald-500/30 transition" title="Başvuruldu olarak işaretle">
                        Başvurdum
                    </button>
                ` : j.status === 'applied' ? `
                    <button data-status-action ${pending ? 'disabled' : ''} onclick="event.stopPropagation(); updateJobStatus('${safeId}', 'interview')" class="px-1.5 py-1 rounded text-[10px] font-bold bg-purple-500/15 hover:bg-purple-500/25 text-purple-300 border border-purple-500/30 transition" title="Mülakata taşı">
                        Mülakat
                    </button>
                ` : j.status === 'interview' ? `
                    <button data-status-action ${pending ? 'disabled' : ''} onclick="event.stopPropagation(); updateJobStatus('${safeId}', 'offer')" class="px-1.5 py-1 rounded text-[10px] font-bold bg-amber-500/15 hover:bg-amber-500/25 text-amber-300 border border-amber-500/30 transition" title="Teklif durumuna al">
                        Teklif
                    </button>
                ` : ''}

                <button onclick="openDetailModal('${safeId}')" class="px-1.5 py-1 rounded text-[10px] bg-dark-surface border border-dark-border text-dark-text hover:text-white transition" title="Detaylar">
                    <svg class="j-icon" viewBox="0 0 24 24" aria-label="Detaylar"><path d="M2 12q10-15 20 0-10 15-20 0Zm13 0a3 3 0 1 1-6 0 3 3 0 1 1 6 0Z"/></svg>
                </button>
                <a href="${safeUrl(j.url)}" target="_blank" rel="noopener noreferrer" class="p-1 rounded bg-cyan-500/15 text-cyan-300 hover:bg-cyan-500 hover:text-black transition" title="İlana Git">
                    <svg class="w-3 h-3" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M10 6H6a2 2 0 00-2 2v10a2 2 0 002 2h10a2 2 0 002-2v-4M14 4h6m0 0v6m0-6L10 14"/></svg>
                </a>
            </div>
        </div>
    </div>
    `
}

// ── Drag & Drop Event Handlers ────────────────────────────────────
let draggedJobId = null

function onKanbanDragStart(e, id) {
    draggedJobId = id
    e.dataTransfer.setData('text/plain', id)
    e.dataTransfer.effectAllowed = 'move'
    const card = document.getElementById(`kanban-card-${id}`)
    if (card) {
        setTimeout(() => card.classList.add('is-dragging'), 0)
    }
}

function onKanbanDragEnd(e) {
    const card = document.querySelector('.kanban-card.is-dragging')
    if (card) card.classList.remove('is-dragging')
    document.querySelectorAll('.kanban-col').forEach(c => c.classList.remove('kanban-drop-target'))
    draggedJobId = null
}

function onKanbanDragOver(e) {
    e.preventDefault()
    e.dataTransfer.dropEffect = 'move'
    const col = e.currentTarget
    if (!col.classList.contains('kanban-drop-target')) {
        col.classList.add('kanban-drop-target')
    }
}

function onKanbanDragLeave(e) {
    const col = e.currentTarget
    col.classList.remove('kanban-drop-target')
}

function onKanbanDrop(e, targetStatus) {
    e.preventDefault()
    const col = e.currentTarget
    col.classList.remove('kanban-drop-target')
    const jobId = draggedJobId || e.dataTransfer.getData('text/plain')
    if (!jobId) return

    const job = STATE.rawJobs.find(x => x.id === jobId)
    if (job && job.status !== targetStatus) {
        updateJobStatus(jobId, targetStatus)
    }
}

// ── Update Job Status ─────────────────────────────────────────────
function syncStatusPending(id) {
    const pending = pendingStatuses.has(id)
    const label = pending ? 'Kaydediliyor…' : ''
    const safeId = safeJsId(id)
    for (const prefix of ['card-', 'kanban-card-']) {
        const card = document.getElementById(prefix + safeId)
        if (!card) continue
        card.querySelector('[role="status"]').textContent = label
        card.querySelectorAll('[data-status-action]').forEach(el => { el.disabled = pending })
        if (prefix === 'kanban-card-') card.draggable = !pending
    }
    if (STATE.selectedJob?.id === id) {
        document.getElementById('modal-status-select').disabled = pending
        document.getElementById('modal-status-label').textContent = label || 'Durum'
    }
}

async function updateJobStatus(id, newStatus, reason) {
    if (pendingStatuses.has(id)) return
    pendingStatuses.add(id)
    const modalSelect = document.getElementById('modal-status-select')
    syncStatusPending(id)
    let result
    try {
        result = await API.updateStatus(id, newStatus, reason)
    } catch (err) {
        console.error('Durum güncellenemedi:', err)
        if (STATE.selectedJob?.id === id && modalSelect) modalSelect.value = STATE.selectedJob.status || 'new'
        applyFilters(false)
        toast('Durum kaydedilemedi. Lütfen tekrar dene.', 'error')
        return
    } finally {
        pendingStatuses.delete(id)
        syncStatusPending(id)
    }

    jobsRevision++
    const targetRaw = STATE.rawJobs.find(x => x.id === id)
    if (!targetRaw) return
    const change = { status: result?.status || newStatus }
    if (result?.applied_at) change.applied_at = result.applied_at
    for (const key of ['availability', 'eligibility', 'ai_action', 'match_score', 'red_flags']) {
        if (result && key in result) change[key] = result[key]
    }
    change.skip_reason = result?.skip_reason || ''
    Object.assign(targetRaw, change)
    recomputeStatsFromRawJobs()
    updateStatsNavbar()
    applyFilters(false)

    if (STATE.selectedJob?.id === id) {
        Object.assign(STATE.selectedJob, change)
        if (modalSelect) modalSelect.value = change.status
        syncModalAppliedAt(STATE.selectedJob)
        renderPosting(STATE.selectedJob)
        const modalBadges = document.getElementById('modal-badges')
        if (modalBadges && targetRaw) {
            const meta = SOURCE_META[targetRaw.source] || { label: targetRaw.source, badge: 'bg-slate-700/30 text-slate-300 border-slate-600' }
            modalBadges.innerHTML = `
                <span class="px-2 py-0.5 rounded text-[10px] font-bold border ${meta.badge}">${escapeHtml(meta.label)}</span>
                ${targetRaw.role_family ? `<span class="px-2 py-0.5 rounded text-[10px] font-medium bg-dark-card text-dark-text border border-dark-border">${escapeHtml(targetRaw.role_family)}</span>` : ''}
                ${getStatusBadge(change.status)}
            `
        }
    }

    const label = STATUS_LABELS[change.status] || change.status
    toast(`Durum güncellendi: ${label}`, 'success')
}

function onModalStatusChange(val) {
    if (STATE.selectedJob) {
        updateJobStatus(STATE.selectedJob.id, val)
    }
}

// ── Category Switching ────────────────────────────────────────────
function setCategory(cat) {
    if (!filterKeys.includes(cat)) return
    STATE.categories = STATE.categories.includes(cat)
        ? STATE.categories.filter(key => key !== cat)
        : [...STATE.categories, cat]
    applyFilters()
}

// ── Search & Filter Controls ──────────────────────────────────────
let searchTimer = null
function handleSearch(val) {
    const topInput = document.getElementById('search-input')
    if (topInput && topInput.value !== val) topInput.value = val
    clearTimeout(searchTimer)
    searchTimer = setTimeout(() => {
        STATE.search = val
        applyFilters()
        if (STATE.marketSkillsOpen && STATE.marketSkillsCache[STATE.marketSkillsDays]) {
            renderMarketSkillsPanel(STATE.marketSkillsCache[STATE.marketSkillsDays])
        }
    }, 200)
}

function matchesKanbanCity(j, code) {
    const loc = lowerText(j.location)
    if (code === 'tr') return isTurkeyJob(j)
    if (code === 'be') return loc.includes('brussel') || loc.includes('bruxelles') || loc.includes('belgium') || hasWord(loc, ['be'])
    if (code === 'nl') return loc.includes('amsterdam') || loc.includes('rotterdam') || loc.includes('eindhoven') || loc.includes('utrecht') || loc.includes('netherlands') || hasWord(loc, ['nl'])
    if (code === 'de') return isGermanyLocation(loc)
    if (code === 'dk') return loc.includes('copenhagen') || loc.includes('københavn') || loc.includes('kobenhavn') || loc.includes('aarhus') || loc.includes('denmark') || hasWord(loc, ['dk'])
    if (code === 'remote') return loc.includes('remote')
    return true
}

function setKanbanCity(cityCode) {
    STATE.kanbanCity = cityCode
    document.querySelectorAll('.kcity-btn').forEach(btn => {
        if (btn.getAttribute('data-kcity') === cityCode) {
            btn.className = "kcity-btn px-2.5 py-1 rounded-lg font-semibold bg-cyan-500/20 text-cyan-300 border border-cyan-500/30 transition"
        } else {
            btn.className = "kcity-btn px-2.5 py-1 rounded-lg font-medium bg-dark-card text-dark-text hover:text-white border border-dark-border transition"
        }
    })
    applyFilters(false)
}

function setKanbanMinScore(val) {
    STATE.kanbanMinScore = parseFloat(val) || 0
    applyFilters(false)
}

function setAction(val) {
    STATE.action = val
    applyFilters()
}

function setStatus(val) {
    STATE.status = val
    applyFilters()
}

function setMaxAge(val) {
    STATE.maxAgeHours = val ? String(val) : ''
    applyFilters()
}

function setSort(val) {
    STATE.sort = val
    applyFilters()
}

function resetFilters() {
    clearTimeout(searchTimer)
    const board = STATE.viewMode === 'kanban'
    Object.assign(STATE, defaultFilters(board))
    document.getElementById('company-query').value = ''
    document.getElementById('search-input').value = ''
    if (board) {
        document.getElementById('kanban-min-score').value = '0'
        STATE.kanbanMinScore = 0
        setKanbanCity('')
    } else applyFilters()
    if (STATE.marketSkillsOpen && STATE.marketSkillsCache[STATE.marketSkillsDays]) {
        renderMarketSkillsPanel(STATE.marketSkillsCache[STATE.marketSkillsDays])
    }
}

// ── Pagination Render ─────────────────────────────────────────────
function renderPagination(total) {
    const pgEl = document.getElementById('pagination')
    const totalPages = Math.ceil(total / STATE.limit)
    if (totalPages <= 1) {
        pgEl.innerHTML = ''
        return
    }

    const windowSize = 7
    let startPage = Math.max(1, STATE.page - Math.floor(windowSize / 2))
    let endPage = startPage + windowSize - 1
    if (endPage > totalPages) {
        endPage = totalPages
        startPage = Math.max(1, endPage - windowSize + 1)
    }

    const pageBtn = (p, label = String(p)) => {
        const isActive = p === STATE.page
        return `
            <button onclick="goToPage(${p})" class="w-8 h-8 rounded-lg text-xs font-semibold transition ${isActive ? 'bg-cyan-500 text-black font-bold shadow-md shadow-cyan-500/20' : 'bg-dark-card border border-dark-border text-dark-text hover:text-white'}">
                ${label}
            </button>
        `
    }

    let html = ''
    if (startPage > 1) {
        html += pageBtn(1)
        if (startPage > 2) {
            html += `<span class="px-1 text-xs text-dark-textMuted select-none">…</span>`
        }
    }
    for (let i = startPage; i <= endPage; i++) {
        html += pageBtn(i)
    }
    if (endPage < totalPages) {
        if (endPage < totalPages - 1) {
            html += `<span class="px-1 text-xs text-dark-textMuted select-none">…</span>`
        }
        html += pageBtn(totalPages)
    }
    pgEl.innerHTML = html
}

function goToPage(p) {
    STATE.page = p
    renderJobs()
    window.scrollTo({ top: 0, behavior: 'smooth' })
}

// ── Loading Skeletons ─────────────────────────────────────────────
function renderLoadingState() {
    const container = document.getElementById('jobs-container')
    container.className = "j-grid"
    container.innerHTML = Array(4).fill(`
        <div class="bg-dark-surface border border-dark-border rounded-xl p-4 space-y-3 animate-pulse">
            <div class="flex justify-between items-center">
                <div class="h-4 bg-slate-800 rounded w-24"></div>
                <div class="h-6 bg-slate-800 rounded w-12"></div>
            </div>
            <div class="h-5 bg-slate-800 rounded w-3/4"></div>
            <div class="h-10 bg-slate-800/60 rounded"></div>
            <div class="flex gap-2">
                <div class="h-4 bg-slate-800 rounded w-16"></div>
                <div class="h-4 bg-slate-800 rounded w-16"></div>
            </div>
        </div>
    `).join('')
}

// ── Toast Notifications ───────────────────────────────────────────
function toast(msg, type = 'info') {
    const container = document.getElementById('toast-container')
    const colors = {
        success: 'bg-emerald-500/90 text-black font-bold',
        error: 'bg-rose-500/90 text-white font-bold',
        info: 'bg-cyan-500/90 text-black font-semibold'
    }
    const el = document.createElement('div')
    el.className = `px-4 py-2.5 rounded-xl text-xs shadow-2xl transition transform translate-y-2 opacity-0 duration-200 flex items-center gap-2 ${colors[type] || colors.info}`
    el.textContent = msg

    container.appendChild(el)
    requestAnimationFrame(() => {
        el.classList.remove('translate-y-2', 'opacity-0')
    })

    setTimeout(() => {
        el.classList.add('opacity-0', 'translate-y-2')
        setTimeout(() => el.remove(), 200)
    }, 3000)
}

// ── HTML Escaping & Safe URL ──────────────────────────────────────
function escapeHtml(str) {
    if (!str) return ''
    return String(str)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;')
}

function safeJsId(id) {
    if (!id) return ''
    // Yalnızca alfanümerik, tire ve alt çizgi karakterlerine izin verir (UUID veya standart ID formatı)
    // Beklenmeyen karakterleri tamamen temizleyerek inline JS event injection riskini sıfırlar
    return String(id).replace(/[^a-zA-Z0-9_-]/g, '')
}

function safeRawUrl(raw) {
    if (!raw) return '#'
    try {
        const u = new URL(String(raw))
        if (!u.username && !u.password && ['http:', 'https:'].includes(u.protocol)) {
            return u.href
        }
    } catch (_) {}
    return '#'
}

function safeUrl(raw) {
    return escapeHtml(safeRawUrl(raw))
}

const esc = escapeHtml

// ── Phase 1: Piyasa Yetenek Açığı (Skill-Gap) Paneli ──────────────
function toggleMarketSkillsPanel() {
    STATE.marketSkillsOpen = !STATE.marketSkillsOpen
    const panel = document.getElementById('market-skills-panel')
    const btn = document.getElementById('market-skills-toggle-btn')
    if (!panel) return

    panel.classList.toggle('hidden', !STATE.marketSkillsOpen)
    btn.setAttribute('aria-expanded', String(STATE.marketSkillsOpen))
    if (STATE.marketSkillsOpen) loadMarketSkills(STATE.marketSkillsDays, false)
}

function setMarketSkillsDays(days) {
    const numDays = Number(days) || 30
    STATE.marketSkillsDays = numDays
    document.querySelectorAll('.ms-period-btn').forEach(btn => {
        const btnDays = Number(btn.getAttribute('data-days'))
        if (btnDays === numDays) {
            btn.className = 'ms-period-btn px-2.5 py-1 rounded-md font-semibold bg-cyan-500/20 text-cyan-300 border border-cyan-500/30 transition'
        } else {
            btn.className = 'ms-period-btn px-2.5 py-1 rounded-md font-medium text-dark-text hover:text-white transition'
        }
    })
    loadMarketSkills(numDays, false)
}

function refreshMarketSkills() {
    loadMarketSkills(STATE.marketSkillsDays, true)
}

async function loadMarketSkills(days = 30, force = false) {
    const bodyEl = document.getElementById('market-skills-body')
    const metaEl = document.getElementById('market-skills-meta')
    if (!bodyEl) return

    if (!force && STATE.marketSkillsCache[days]) {
        marketSkillsReqSeq++
        STATE.marketSkillsLoading = false
        renderMarketSkillsPanel(STATE.marketSkillsCache[days])
        return
    }

    const reqSeq = ++marketSkillsReqSeq
    STATE.marketSkillsLoading = true
    if (metaEl) metaEl.textContent = 'Analiz ediliyor...'
    bodyEl.innerHTML = `
        <div class="grid grid-cols-1 md:grid-cols-3 gap-3 animate-pulse">
            ${Array(3).fill('<div class="h-44 rounded-xl bg-dark-card/70 border border-dark-border p-3 space-y-2"><div class="h-4 bg-slate-800 rounded w-1/2"></div><div class="h-3 bg-slate-800/70 rounded w-full"></div><div class="h-3 bg-slate-800/70 rounded w-5/6"></div><div class="h-3 bg-slate-800/70 rounded w-2/3"></div></div>').join('')}
        </div>
    `

    try {
        const data = await API.getMarketSkills(days)
        if (reqSeq !== marketSkillsReqSeq || STATE.marketSkillsDays !== days) return
        STATE.marketSkillsCache[days] = data
        renderMarketSkillsPanel(data)
    } catch (err) {
        if (reqSeq !== marketSkillsReqSeq || STATE.marketSkillsDays !== days) return
        if (metaEl) metaEl.textContent = ''
        bodyEl.innerHTML = `
            <div class="p-4 rounded-xl bg-rose-500/10 border border-rose-500/30 flex flex-wrap items-center justify-between gap-3 text-xs text-rose-300">
                <div class="flex items-center gap-2">
                    <span>⚠</span>
                    <span>Piyasa yetenek analizi yüklenemedi: ${escapeHtml(err.message)}</span>
                </div>
                <button type="button" onclick="loadMarketSkills(${days}, true)" class="px-3 py-1 rounded-lg bg-rose-500/20 hover:bg-rose-500/30 text-rose-200 border border-rose-500/40 font-semibold transition">
                    Yeniden Dene
                </button>
            </div>
        `
    } finally {
        if (reqSeq === marketSkillsReqSeq) {
            STATE.marketSkillsLoading = false
        }
    }
}

function toPercent(freq) {
    const val = Math.round((Number(freq) || 0) * 100)
    return Math.max(0, Math.min(100, val))
}

function renderMarketSkillsPanel(data) {
    const bodyEl = document.getElementById('market-skills-body')
    const metaEl = document.getElementById('market-skills-meta')
    if (!bodyEl) return

    const totalJobs = Number(data && data.total_jobs) || 0
    const applyJobs = Number(data && data.apply_jobs) || 0
    const watchJobs = Number(data && data.watch_jobs) || 0
    const periodDays = Number(data && data.period_days) || STATE.marketSkillsDays

    if (metaEl) {
        metaEl.textContent = `Son ${periodDays} gün · ${totalJobs} ilan · ${applyJobs} Apply · ${watchJobs} Watch`
    }

    const topSkills = Array.isArray(data && data.top_market_skills) ? data.top_market_skills.slice(0, 8) : []
    const gapSkills = Array.isArray(data && data.gap_skills) ? data.gap_skills.slice(0, 12) : []
    const matchSkills = Array.isArray(data && data.matching_skills) ? data.matching_skills.slice(0, 12) : []
    const topCompanies = Array.isArray(data && data.top_companies) ? data.top_companies.slice(0, 6) : []

    if (totalJobs === 0 || (topSkills.length === 0 && gapSkills.length === 0 && matchSkills.length === 0)) {
        bodyEl.innerHTML = `
            <div class="py-8 text-center rounded-xl bg-dark-card/50 border border-dashed border-dark-border text-xs text-dark-textMuted space-y-1">
                <div class="font-semibold text-dark-textHeading">Son ${periodDays} günde yeterli veri bulunamadı</div>
                <p>Yeni ilanlar tarandığında piyasa yetenek açığı analizi burada görünecektir.</p>
            </div>
        `
        return
    }

    const activeSearchLower = (STATE.search || '').trim().toLowerCase()

    const topHtml = topSkills.length > 0
        ? topSkills.map(item => {
            const pct = toPercent(item.frequency)
            const count = Number(item.count) || 0
            return `
            <div class="space-y-1">
                <div class="flex items-center justify-between gap-2 text-[11px]">
                    <span class="font-semibold text-slate-200 truncate">${escapeHtml(item.skill)}</span>
                    <span class="font-mono text-[10px] text-cyan-300 whitespace-nowrap">${count} · %${pct}</span>
                </div>
                <div class="h-1.5 rounded-full bg-dark-surface overflow-hidden border border-white/5">
                    <div class="h-full rounded-full bg-gradient-to-r from-cyan-500 to-indigo-500" style="width: ${pct}%"></div>
                </div>
            </div>`
        }).join('')
        : '<div class="text-[11px] text-dark-textMuted italic">Veri yok</div>'

    const gapHtml = gapSkills.length > 0
        ? `<div class="flex flex-wrap gap-1.5">${gapSkills.map(item => {
            const pct = toPercent(item.frequency)
            const count = Number(item.count) || 0
            const skillName = item.skill || ''
            const isSelected = activeSearchLower && activeSearchLower === skillName.toLowerCase()
            const cls = isSelected
                ? 'bg-rose-500/25 text-rose-200 border-rose-400 ring-1 ring-rose-400/70'
                : 'bg-amber-500/10 hover:bg-amber-500/20 text-amber-300 border-amber-500/30 hover:border-amber-400/60'
            return `
            <button type="button" data-skill="${escapeHtml(skillName)}" onclick="filterJobsBySkill(this.dataset.skill)" class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11px] font-medium border transition cursor-pointer ${cls}" title="Bu beceriyi aramada filtrele">
                <span>${escapeHtml(skillName)}</span>
                <span class="font-mono text-[10px] opacity-80">${count} (%${pct})</span>
            </button>`
        }).join('')}</div>`
        : '<div class="text-[11px] text-emerald-400/90 italic">Belirgin bir yetenek açığı tespit edilmedi </div>'

    const matchHtml = matchSkills.length > 0
        ? `<div class="flex flex-wrap gap-1.5">${matchSkills.map(item => {
            const pct = toPercent(item.frequency)
            const count = Number(item.count) || 0
            return `
            <span class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11px] font-medium bg-emerald-500/10 text-emerald-300 border border-emerald-500/25">
                <span>✓</span>
                <span>${escapeHtml(item.skill)}</span>
                <span class="font-mono text-[10px] opacity-80">${count} (%${pct})</span>
            </span>`
        }).join('')}</div>`
        : '<div class="text-[11px] text-dark-textMuted italic">Eşleşen beceri kaydı bulunamadı</div>'

    const companiesHtml = topCompanies.length > 0
        ? `
        <div class="pt-2 border-t border-dark-border/70 flex flex-wrap items-center gap-1.5 text-[11px]">
            <span class="text-dark-textMuted font-medium mr-1">Öne Çıkan Şirketler:</span>
            ${topCompanies.map(c => {
                const name = c.company || ''
                const avg = Number(c.avg_score || 0).toFixed(1)
                const cnt = Number(c.job_count) || 0
                return `<button type="button" data-skill="${escapeHtml(name)}" onclick="filterJobsBySkill(this.dataset.skill)" class="px-2 py-0.5 rounded-md bg-dark-card hover:border-cyan-500/40 border border-dark-border text-slate-200 hover:text-cyan-300 transition font-medium" title="Bu şirketin ilanlarını filtrele">${escapeHtml(name)} <span class="font-mono text-[10px] text-cyan-400">(${cnt} · ${avg})</span></button>`
            }).join('')}
        </div>`
        : ''

    bodyEl.innerHTML = `
        <div class="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div class="p-3.5 rounded-xl bg-dark-card/80 border border-dark-border space-y-2.5">
                <div class="font-bold text-xs text-cyan-300 flex items-center justify-between">
                    <span>Piyasada En Çok İstenen</span>
                    <span class="text-[10px] font-mono text-dark-textMuted">İlk ${topSkills.length}</span>
                </div>
                <div class="space-y-2">${topHtml}</div>
            </div>

            <div class="p-3.5 rounded-xl bg-dark-card/80 border border-amber-500/25 space-y-2.5">
                <div class="font-bold text-xs text-amber-300 flex items-center justify-between">
                    <span>CV'nde Eksik / Güçlendirilecek</span>
                    <span class="text-[10px] font-normal text-dark-textMuted">Tıkla &amp; Filtrele</span>
                </div>
                <div>${gapHtml}</div>
            </div>

            <div class="p-3.5 rounded-xl bg-dark-card/80 border border-emerald-500/25 space-y-2.5">
                <div class="font-bold text-xs text-emerald-300 flex items-center justify-between">
                    <span>✓ Güçlü Eşleşmelerin</span>
                    <span class="text-[10px] font-mono text-dark-textMuted">${matchSkills.length} beceri</span>
                </div>
                <div>${matchHtml}</div>
            </div>
        </div>
        ${companiesHtml}
    `
}

function filterJobsBySkill(skill) {
    const normalized = (skill || '').trim()
    if (!normalized) return

    const current = (STATE.search || '').trim()
    const next = current.toLowerCase() === normalized.toLowerCase() ? '' : normalized

    clearTimeout(searchTimer)
    STATE.search = next
    const topInput = document.getElementById('search-input')
    if (topInput) topInput.value = next

    applyFilters(true)
    if (STATE.marketSkillsOpen && STATE.marketSkillsCache[STATE.marketSkillsDays]) {
        renderMarketSkillsPanel(STATE.marketSkillsCache[STATE.marketSkillsDays])
    }
    if (next) {
        toast(`Arama filtrelendi: "${next}"`, 'info')
    } else {
        toast('Arama filtresi temizlendi', 'info')
    }
}

// ── Phase 2: Canlı Tazelik (Live Freshness) Yardımcıları ──────────
function parseValidDate(raw) {
    if (!raw) return null
    const d = new Date(raw)
    if (Number.isNaN(d.getTime())) return null
    if (d.getUTCFullYear() <= 1970) return null
    return d
}

function getEffectiveDate(job) {
    if (!job) return null
    const date = parseValidDate(job.effective_posted_at) || parseValidDate(job.posted_at) || parseValidDate(job.scraped_at)
    return date && date.getTime() <= Date.now() + 3600000 ? date : null
}

// Güncellik yalnız sıralamayı değiştirir. Model puanını ve saklanan kararı değiştirmez.
function opportunityTier(job, now) {
    const date = getEffectiveDate(job)
    const hours = date ? (now - date.getTime()) / 3600000 : Infinity
    const group = hours < -1 ? 3 : hours < 24 ? 0 : hours < 72 ? 1 : hours < 168 ? 2 : 3
    const decision = job.ai_action === 'skip' ? 2 : job.ai_action === 'watch' ? 1 : 0
    // Üç haftalık bir ilanın puanı, bugün kontrol edilecek bir fırsatı gölgelemesin.
    if (date && decision !== 2 && hours > 14 * 24) return 7 + decision / 2
    return decision * 4 + group
}

function getFreshnessBoost(job, nowMs = Date.now()) {
    const d = getEffectiveDate(job)
    if (!d) return 0
    const ageHours = Math.max(0, nowMs - d.getTime()) / 3600000
    if (ageHours < 24) return 0.8
    if (ageHours < 72) return 0.4
    return 0
}

function formatRelativeAge(diffHours) {
    if (diffHours < 1) return 'Son 1 saat'
    if (diffHours < 24) return `${Math.floor(diffHours)} sa önce`
    const days = Math.floor(diffHours / 24)
    return `${days} gün önce`
}

function formatFreshnessBadge(job) {
    const d = getEffectiveDate(job)
    if (!d) return ''
    const diffHours = Math.max(0, Date.now() - d.getTime()) / 3600000
    const dateStr = d.toLocaleDateString('tr-TR')
    const hasPosted = Boolean(parseValidDate(job.posted_at))
    const tooltip = hasPosted ? `İlan tarihi: ${dateStr}` : `Tarama tarihi (ilan tarihi yok): ${dateStr}`

    return `<span class="text-[11px] text-dark-textMuted" title="${escapeHtml(tooltip)}">· ${escapeHtml(formatRelativeAge(diffHours))}</span>`
}

function formatModalPostedText(job) {
    const effDate = getEffectiveDate(job)
    if (!effDate) return 'Tarih belirtilmedi'
    const diffHours = Math.max(0, Date.now() - effDate.getTime()) / 3600000
    const rel = diffHours < 0.5 ? 'Yeni' : formatRelativeAge(diffHours)
    const formatted = effDate.toLocaleDateString('tr-TR', { day: '2-digit', month: '2-digit', year: 'numeric' })
    const hasPosted = Boolean(parseValidDate(job.posted_at))
    return hasPosted ? `${rel} · ${formatted}` : `${rel} · ${formatted} (tarama tarihi)`
}

const OUTREACH_STATUS_META = {
    none:        { label: 'Henüz Yok',    badge: '',                     cls: '' },
    drafted:     { label: 'Taslak Hazır', badge: 'Outreach: Taslak',     cls: 'bg-indigo-500/15 text-indigo-300 border-indigo-500/30' },
    sent:        { label: 'Gönderildi',   badge: 'Outreach: Gönderildi', cls: 'bg-sky-500/15 text-sky-300 border-sky-500/30' },
    followed_up: { label: 'Takip Edildi', badge: 'Outreach: Takip',      cls: 'bg-amber-500/15 text-amber-300 border-amber-500/30' },
    replied:     { label: 'Yanıt Geldi',  badge: 'Outreach: Yanıt',      cls: 'bg-emerald-500/20 text-emerald-300 border-emerald-500/40' }
}

function extractDateYMD(raw) {
    if (!raw) return ''
    const s = String(raw).trim()
    const m = s.match(/^(\d{4})-(\d{2})-(\d{2})/)
    if (m) {
        return parseInt(m[1], 10) > 1970 ? `${m[1]}-${m[2]}-${m[3]}` : ''
    }
    const d = parseValidDate(s)
    if (!d) return ''
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function getTodayYMD() {
    const now = new Date()
    return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
}

function renderTrackingBadges(j, compact = false) {
    const badges = []
    const textCls = compact ? 'px-1.5 py-0.5 rounded text-[9px]' : 'px-1.5 py-0.5 rounded text-[10px]'

    if (j.has_tailored) {
        badges.push(`<span class="${textCls} font-semibold border bg-cyan-500/15 text-cyan-300 border-cyan-500/30" title="ATS CV & Ön Yazı kiti hazır">CV</span>`)
    }

    const rawOutreach = (j.outreach_status || 'none').toLowerCase()
    const outreachKey = (rawOutreach !== 'none' && Object.prototype.hasOwnProperty.call(OUTREACH_STATUS_META, rawOutreach))
        ? rawOutreach
        : (j.has_cold_outreach ? 'drafted' : 'none')
    if (outreachKey !== 'none' && OUTREACH_STATUS_META[outreachKey]) {
        const om = OUTREACH_STATUS_META[outreachKey]
        badges.push(`<span class="${textCls} font-semibold border ${om.cls}" title="Outreach durumu: ${escapeHtml(om.label)}">${escapeHtml(om.badge)}</span>`)
    }

    if (j.has_interview_prep) {
        badges.push(`<span class="${textCls} font-semibold border bg-purple-500/15 text-purple-300 border-purple-500/30" title="Mülakat hazırlık kiti hazır">Prep</span>`)
    }

    const followYmd = extractDateYMD(j.follow_up_at)
    if (followYmd) {
        const todayYmd = getTodayYMD()
        const [yr, mo, day] = followYmd.split('-')
        if (followYmd < todayYmd) {
            badges.push(`<span class="${textCls} font-semibold border bg-rose-500/15 text-rose-300 border-rose-500/30" title="Gecikmiş takip tarihi: ${escapeHtml(`${day}.${mo}.${yr}`)}">Takip Günü</span>`)
        } else if (followYmd === todayYmd) {
            badges.push(`<span class="${textCls} font-semibold border bg-amber-500/15 text-amber-300 border-amber-500/30" title="Bugün takip günü: ${escapeHtml(`${day}.${mo}.${yr}`)}">Takip Günü</span>`)
        } else {
            badges.push(`<span class="${textCls} font-medium border bg-slate-700/30 text-slate-300 border-slate-600/40" title="Planlı takip tarihi: ${escapeHtml(`${day}.${mo}.${yr}`)}">${escapeHtml(`${day}.${mo}`)}</span>`)
        }
    }

    const noteText = (j.notes || '').trim()
    if (noteText) {
        const tip = noteText.length > 160 ? `${noteText.slice(0, 157)}...` : noteText
        badges.push(`<span class="${textCls} font-medium border bg-amber-500/10 text-amber-200 border-amber-500/20" title="${escapeHtml(tip)}">Not</span>`)
    }

    return badges.join('')
}

function syncModalAppliedAt(j) {
    const appliedEl = document.getElementById('modal-applied-at')
    if (!appliedEl) return
    const appliedDate = parseValidDate(j && j.applied_at)
    if (appliedDate) {
        appliedEl.textContent = `Başvuru: ${appliedDate.toLocaleDateString('tr-TR')}`
        appliedEl.classList.remove('hidden')
    } else {
        appliedEl.textContent = ''
        appliedEl.classList.add('hidden')
    }
}

function syncModalTrackingFields(j) {
    const outreachEl = document.getElementById('modal-outreach-status')
    if (outreachEl) outreachEl.value = j.outreach_status || 'none'

    const followUpEl = document.getElementById('modal-followup-date')
    if (followUpEl) followUpEl.value = extractDateYMD(j.follow_up_at)

    const notesEl = document.getElementById('modal-notes-input')
    if (notesEl) notesEl.value = j.notes || ''

    syncModalAppliedAt(j)
}

function setFollowUpDaysAhead(days = 5) {
    const input = document.getElementById('modal-followup-date')
    if (!input) return
    const d = new Date()
    d.setDate(d.getDate() + days)
    input.value = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

function clearFollowUpDate() {
    const input = document.getElementById('modal-followup-date')
    if (input) input.value = ''
}

async function saveJobTracking() {
    if (!STATE.selectedJob) return
    const jobId = STATE.selectedJob.id
    const sessionId = modalSessionId
    const reqSeq = ++trackingReqSeq

    const outreachEl = document.getElementById('modal-outreach-status')
    const followUpEl = document.getElementById('modal-followup-date')
    const notesEl = document.getElementById('modal-notes-input')
    const saveBtn = document.getElementById('modal-save-tracking-btn')
    const savedBadge = document.getElementById('modal-tracking-saved-badge')

    const payload = {
        outreach_status: outreachEl ? outreachEl.value : 'none',
        follow_up_at: followUpEl ? (followUpEl.value || '') : '',
        notes: notesEl ? notesEl.value : ''
    }

    if (saveBtn) {
        saveBtn.disabled = true
        saveBtn.innerHTML = '<span>⏳</span><span>Kaydediliyor...</span>'
    }
    if (savedBadge) savedBadge.classList.add('hidden')

    try {
        const updated = await API.updateTracking(jobId, payload)
        jobsRevision++
        // Tracking responses also include status. A concurrent status change owns that field.
        const base = updated?.id ? updated : payload
        const merged = {
            follow_up_at: base.follow_up_at || null,
            notes: base.notes ?? '',
            outreach_status: base.outreach_status || 'none'
        }

        const rawIdx = STATE.rawJobs.findIndex(x => x.id === jobId)
        if (rawIdx !== -1) STATE.rawJobs[rawIdx] = { ...STATE.rawJobs[rawIdx], ...merged }
        const filtIdx = STATE.filteredJobs.findIndex(x => x.id === jobId)
        if (filtIdx !== -1) STATE.filteredJobs[filtIdx] = { ...STATE.filteredJobs[filtIdx], ...merged }

        applyFilters(false)

        if (isActiveModalJob(jobId, sessionId) && reqSeq === trackingReqSeq) {
            STATE.selectedJob = { ...STATE.selectedJob, ...merged }
            syncModalTrackingFields(STATE.selectedJob)
            if (savedBadge) {
                savedBadge.classList.remove('hidden')
                if (trackingSavedTimer) clearTimeout(trackingSavedTimer)
                trackingSavedTimer = setTimeout(() => {
                    const b = document.getElementById('modal-tracking-saved-badge')
                    if (b) b.classList.add('hidden')
                }, 2500)
            }
        }

        toast('Takip bilgileri kaydedildi', 'success')
    } catch (err) {
        console.error('Tracking update error:', err)
        toast(`Takip kaydedilemedi: ${err.message}`, 'error')
    } finally {
        if (saveBtn && isActiveModalJob(jobId, sessionId) && reqSeq === trackingReqSeq) {
            saveBtn.disabled = false
            saveBtn.innerHTML = '<span>Takibi Kaydet</span>'
        }
    }
}

function refreshJobCardInView(jobId) {
    const safeId = safeJsId(jobId)
    const job = STATE.rawJobs.find(x => x.id === jobId)
    if (!job) return
    const feedCard = document.getElementById(`card-${safeId}`)
    if (feedCard) {
        feedCard.outerHTML = renderJobCard(job)
    }
    const kanbanCard = document.getElementById(`kanban-card-${safeId}`)
    if (kanbanCard) {
        kanbanCard.outerHTML = renderKanbanCard(job)
    }
}

function setFieldText(id, val) {
    const el = document.getElementById(id)
    if (!el) return
    const text = val == null ? '' : String(val)
    if (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT') {
        el.value = text
    } else {
        el.textContent = text
    }
}

function getFieldText(id) {
    const el = document.getElementById(id)
    if (!el) return ''
    if (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT') {
        return el.value || ''
    }
    return el.textContent || ''
}

function updateOutreachNoteCounter(text) {
    const counterEl = document.getElementById('outreach-note-counter')
    if (!counterEl) return
    const len = Array.from(text || '').length
    counterEl.textContent = `${len} / 200`
    if (len > 200) {
        counterEl.className = 'px-1.5 py-0.5 rounded bg-rose-500/15 border border-rose-500/30 font-mono text-[10px] text-rose-300'
    } else {
        counterEl.className = 'px-1.5 py-0.5 rounded bg-dark-surface border border-dark-border font-mono text-[10px] text-emerald-400'
    }
}

function postingSummary(j) {
    const state = {open:'Açık', closed:'Kapalı'}[j.availability] || 'Açık olduğu doğrulanmadı'
    const eligibility = {review:'Kontrol gerekli', blocked:'Engel var'}[j.eligibility]
    const parts = [state, j.deadline && 'Son gün ' + j.deadline, eligibility, j.eligibility_reason]
    return `<p class="text-xs ${eligibility || j.availability === 'closed' ? 'text-amber-300' : 'text-slate-400'}">${escapeHtml(parts.filter(Boolean).join(' · '))}</p>`
}

function supportsATS(raw) {
    try {
        const u = new URL(raw)
        if (u.protocol !== 'https:' || u.username || u.password || u.port) return false
        const path = u.pathname
        switch (u.hostname) {
            case 'boards.greenhouse.io':
            case 'job-boards.greenhouse.io': return /^\/[\w-]{1,100}\/jobs\/\d{1,120}\/?$/.test(path)
            case 'jobs.smartrecruiters.com': return /^\/[\w-]{1,100}\/\d{1,120}\/?$/.test(path)
            case 'jobs.lever.co': return /^\/[\w-]{1,100}\/[\da-f]{8}-(?:[\da-f]{4}-){3}[\da-f]{12}\/?$/i.test(path)
        }
    } catch {}
    return false
}

const checking = new Set()
function renderPosting(j) {
    const info = document.getElementById('posting-info')
    const checked = parseValidDate(j.checked_at)
    info.innerHTML = postingSummary(j) + (checked ? 'Son kontrol · ' + checked.toLocaleString('tr-TR') : '')
    const ats = document.getElementById('ats-check')
    ats.hidden = !supportsATS(j.url)
    ats.style.display = ats.hidden ? 'none' : ''
    ats.disabled = checking.has(j.id)
    document.getElementById('manual-check').disabled = checking.has(j.id) || j.skip_reason === 'closed' || Boolean(j.deadline && j.deadline < getTodayYMD())
}

async function checkPosting(manual) {
    const job = STATE.selectedJob
    if (!job || checking.has(job.id)) return
    if (manual && !window.confirm('İşveren sayfasında bu ilanın hâlâ açık olduğunu bizzat kontrol ettin mi?')) return
    checking.add(job.id)
    renderPosting(job)
    try {
        const updated = await requestJSON(`/api/jobs/${encodeURIComponent(job.id)}/check${manual ? '?manual=true' : ''}`, {method:'POST'})
        jobsRevision++
        const change = {availability:updated.availability, checked_at:updated.checked_at}
        const current = STATE.rawJobs.find(j => j.id === job.id)
        if (current) {
            if (current.status === updated.status) change.ai_action = updated.ai_action
            Object.assign(current, change)
        }
        if (STATE.selectedJob?.id === job.id) Object.assign(STATE.selectedJob, change)
        recomputeStatsFromRawJobs()
        updateStatsNavbar()
        applyFilters(false)
    } catch (err) {
        toast(err.message, 'error')
    } finally {
        checking.delete(job.id)
        if (STATE.selectedJob?.id === job.id) renderPosting(STATE.selectedJob)
    }
}

async function addManual(form) {
    const save = form.querySelector('[type=submit]')
    if (save.disabled) return
    const error = document.getElementById('manual-error')
    error.textContent = ''
    const raw = Object.fromEntries(new FormData(form))
    const fields = Object.fromEntries(
        Object.entries(raw).map(([k, v]) => [k, typeof v === 'string' ? v.trim() : v])
    )
    if (!fields.title || !fields.company) {
        error.textContent = 'Pozisyon ve şirket alanları boş bırakılamaz.'
        return
    }
    if (!/^https:\/\//i.test(fields.url) || safeRawUrl(fields.url) === '#') {
        error.textContent = 'Kullanıcı bilgisi içermeyen bir HTTPS bağlantısı gir.'
        return
    }
    save.disabled = true
    try {
        const job = await requestJSON('/api/jobs', {method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(fields)})
        jobsRevision++
        STATE.rawJobs = [job, ...STATE.rawJobs.filter(j => j.id !== job.id)]
        form.reset()
        document.getElementById('manual').close()
        setQueue('manual')
        recomputeStatsFromRawJobs()
        updateStatsNavbar()
        toast('İlan puansız kaydedildi', 'success')
    } catch (err) {
        error.textContent = err.message
    } finally {
        save.disabled = false
    }
}
