import './app.css'
import Alpine from 'alpinejs'
import ApexCharts from 'apexcharts'

window.Alpine = Alpine
window.ApexCharts = ApexCharts

/* ------------------------------------------------------------------ */
/* Formatting helpers (IDR + locale)                                    */
/* ------------------------------------------------------------------ */
const nf = new Intl.NumberFormat('id-ID')

const rp = (v) => 'Rp ' + nf.format(v)

const rpShort = (v) => {
  const abs = Math.abs(v)
  if (abs >= 1e9) return 'Rp ' + (v / 1e9).toFixed(1).replace('.', ',') + ' M'
  if (abs >= 1e6) return 'Rp ' + Math.round(v / 1e6) + ' jt'
  if (abs >= 1e3) return 'Rp ' + Math.round(v / 1e3) + ' rb'
  return rp(v)
}

const cssVar = (name, fallback) =>
  getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback

const isDark = () => document.documentElement.classList.contains('dark')

/* ------------------------------------------------------------------ */
/* Theme store — light/dark toggle, persisted in localStorage + cookie  */
/* ------------------------------------------------------------------ */
Alpine.store('theme', {
  dark: false,

  init() {
    const stored = localStorage.getItem('ax-theme')
    this.dark = stored
      ? stored === 'dark'
      : window.matchMedia('(prefers-color-scheme: dark)').matches
    document.documentElement.classList.toggle('dark', this.dark)
  },

  toggle() {
    this.dark = !this.dark
    document.documentElement.classList.toggle('dark', this.dark)
    try {
      localStorage.setItem('ax-theme', this.dark ? 'dark' : 'light')
      document.cookie =
        'ax-theme=' + (this.dark ? 'dark' : 'light') + ';path=/;max-age=31536000;samesite=lax'
    } catch (e) {
      /* private mode — theme just won't persist */
    }
    // Let charts re-render with the new token colors.
    window.dispatchEvent(new Event('theme-changed'))
  },
})

/* ------------------------------------------------------------------ */
/* UI store — sidebar collapse (desktop) + drawer (mobile)              */
/* ------------------------------------------------------------------ */
/* ------------------------------------------------------------------ */
/* Collapsible navigation groups                                        */
/* ------------------------------------------------------------------ */
/* Which groups a person collapsed is remembered per browser, next to the sidebar's own
   collapsed flag. The one rule that matters: the group holding the current page is always
   forced open — otherwise collapsing a group would hide the page you are looking at. */
const NAV_COLLAPSE_KEY = 'ax-nav-collapsed'

function readCollapsedNav() {
  try {
    const raw = JSON.parse(localStorage.getItem(NAV_COLLAPSE_KEY) || '[]')
    return Array.isArray(raw) ? raw.filter((k) => typeof k === 'string') : []
  } catch (e) {
    return []
  }
}

function writeCollapsedNav(keys) {
  try {
    localStorage.setItem(NAV_COLLAPSE_KEY, JSON.stringify(keys))
  } catch (e) {
    /* ignore: a browser that refuses storage still gets a working menu */
  }
}

Alpine.data('navSection', (key) => ({
  open: true,

  init() {
    // The page you are on wins over a remembered collapse.
    if (this.$el.querySelector('.nav-item-active')) {
      this.open = true
      const stored = readCollapsedNav()
      if (stored.includes(key)) writeCollapsedNav(stored.filter((k) => k !== key))
      return
    }
    this.open = !readCollapsedNav().includes(key)
  },

  toggle() {
    this.open = !this.open
    const stored = new Set(readCollapsedNav())
    if (this.open) stored.delete(key)
    else stored.add(key)
    writeCollapsedNav([...stored])
  },
}))

Alpine.store('ui', {
  sidebarCollapsed: false,
  mobileNav: false,

  init() {
    this.sidebarCollapsed = localStorage.getItem('ax-sidebar') === '1'
  },

  toggleSidebar() {
    this.sidebarCollapsed = !this.sidebarCollapsed
    try {
      localStorage.setItem('ax-sidebar', this.sidebarCollapsed ? '1' : '0')
    } catch (e) {
      /* ignore */
    }
    // Charts need a nudge after the width transition.
    setTimeout(() => window.dispatchEvent(new Event('resize')), 260)
  },
})

/* ------------------------------------------------------------------ */
/* Reusable Alpine components                                           */
/* ------------------------------------------------------------------ */
Alpine.data('dropdown', () => ({
  open: false,
  toggle() {
    this.open = !this.open
  },
  close() {
    this.open = false
  },
}))

// Flash messages disappear on their own but stay dismissible.
Alpine.data('flash', () => ({
  visible: true,
  init() {
    setTimeout(() => {
      this.visible = false
    }, 8000)
  },
}))

Alpine.data('loginForm', () => ({
  username: '',
  password: '',
  showPassword: false,
  submitting: false,
  fill(u, p) {
    this.username = u
    this.password = p
  },
  submit() {
    this.submitting = true
  },
}))

/* ------------------------------------------------------------------ */
/* Charts — options are rebuilt on theme change so token colors follow  */
/* ------------------------------------------------------------------ */
function baseChart(height) {
  return {
    chart: {
      height,
      fontFamily: 'Inter, ui-sans-serif, system-ui, sans-serif',
      foreColor: cssVar('--text-2', '#64748b'),
      toolbar: { show: false },
      zoom: { enabled: false },
      animations: { speed: 400, animateGradually: { enabled: true } },
      parentHeightOffset: 0,
    },
    colors: [cssVar('--primary', '#219bf8')],
    dataLabels: { enabled: false },
    grid: {
      borderColor: cssVar('--chart-grid', '#e8edf3'),
      strokeDashArray: 4,
      padding: { left: 6, right: 6 },
    },
    legend: {
      show: false,
      position: 'top',
      horizontalAlign: 'right',
      fontSize: '13px',
      markers: { size: 6, shape: 'circle' },
      labels: { colors: cssVar('--text-2', '#64748b') },
    },
    tooltip: {
      theme: isDark() ? 'dark' : 'light',
      style: { fontFamily: 'Inter, ui-sans-serif, system-ui, sans-serif' },
    },
    xaxis: {
      axisBorder: { show: false },
      axisTicks: { show: false },
      labels: {
        style: { fontSize: '12px', colors: cssVar('--text-3', '#aba9a8') },
      },
    },
    yaxis: {
      labels: {
        style: { fontSize: '12px', colors: cssVar('--text-3', '#aba9a8') },
        formatter: (v) => rpShort(v),
      },
    },
    states: {
      hover: { filter: { type: 'lighten', value: 0.04 } },
      active: { filter: { type: 'none' } },
    },
  }
}

const cashFlowLabels = Array.from({ length: 30 }, (_, i) => `${i + 1} Sep`)
const cashFlowIncome = [
  3850000, 4120000, 3980000, 5240000, 4610000, 2980000, 2650000, 4470000, 5120000, 4880000,
  4230000, 5570000, 6010000, 3120000, 2870000, 4780000, 5320000, 5090000, 4460000, 5840000,
  6220000, 3350000, 3010000, 4930000, 5580000, 5270000, 4650000, 6120000, 6480000, 5220000,
]
const cashFlowExpense = [
  2450000, 2780000, 3120000, 2960000, 3310000, 1980000, 1650000, 2890000, 3540000, 3180000,
  2760000, 3620000, 3980000, 2140000, 1870000, 3050000, 3410000, 3260000, 2940000, 3720000,
  4010000, 2260000, 2030000, 3180000, 3570000, 3390000, 3010000, 3890000, 4120000, 3440000,
]

/* Finance pages embed their aggregated payload in a JSON script tag, so the
   chart directive stays the same everywhere and nothing round-trips to the API. */
function chartPayload() {
  const el = document.getElementById('ax-chart-data')
  if (!el) return null
  try {
    return JSON.parse(el.textContent || '{}')
  } catch (err) {
    return null
  }
}

function moneyTooltip(opts) {
  return { ...opts.tooltip, y: { formatter: (v) => rp(v) } }
}

const donutPalette = ['--primary', '--accent-mid', '--accent-light', '--success', '--warning', '--danger']

function categoryDonut(dataKey) {
  const d = chartPayload() || {}
  const labels = d.catLabels || []
  const values = d.catValues || []
  const opts = baseChart(260)
  return {
    ...opts,
    chart: { ...opts.chart, type: 'donut' },
    series: values,
    labels,
    colors: donutPalette.map((token, i) => cssVar(token, ['#219bf8', '#49bbe9', '#a3e5f0', '#10b981', '#f59e0b', '#ef4444'][i])),
    legend: { ...opts.legend, show: true, position: 'bottom' },
    stroke: { width: 2, colors: [cssVar('--bg-surface', '#ffffff')] },
    plotOptions: {
      pie: { donut: { size: '62%', labels: {
        show: true,
        total: { show: true, label: 'Total', formatter: (w) => rp(w.globals.seriesTotals.reduce((a, b) => a + b, 0)) },
      } } },
    },
    tooltip: moneyTooltip(opts),
  }
}

function monthlyFlow(dataKey) {
  const d = chartPayload() || {}
  const opts = baseChart(280)
  return {
    ...opts,
    chart: { ...opts.chart, type: 'area' },
    series: [
      { name: 'Masuk', data: d.income || [] },
      { name: 'Keluar', data: d.expense || [] },
    ],
    colors: [cssVar('--primary', '#219bf8'), cssVar('--accent-mid', '#49bbe9')],
    stroke: { curve: 'smooth', width: 2.5 },
    fill: {
      type: 'gradient',
      gradient: { shadeIntensity: 0.4, opacityFrom: 0.24, opacityTo: 0.02, stops: [0, 92, 100] },
    },
    legend: { ...opts.legend, show: true },
    xaxis: { ...opts.xaxis, categories: d.labels || [] },
    tooltip: moneyTooltip(opts),
  }
}

function ownerFlowChart() {
  const d = chartPayload() || {}
  const opts = baseChart(300)
  return {
    ...opts,
    chart: { ...opts.chart, type: 'line' },
    series: [
      { name: 'Pemasukan', type: 'column', data: d.income || [] },
      { name: 'Pengeluaran', type: 'column', data: d.expense || [] },
      { name: 'Saldo Berjalan', type: 'line', data: d.run || [] },
    ],
    colors: [cssVar('--success', '#10b981'), cssVar('--warning', '#f59e0b'), cssVar('--primary', '#219bf8')],
    stroke: { width: [0, 0, 3], curve: 'smooth' },
    plotOptions: { bar: { borderRadius: 4, borderRadiusApplication: 'end', columnWidth: '52%' } },
    legend: { ...opts.legend, show: true },
    xaxis: { ...opts.xaxis, categories: d.labels || [] },
    tooltip: moneyTooltip(opts),
  }
}

const chartBuilders = {
  cashFlow() {
    const opts = baseChart(300)
    return {
      ...opts,
      chart: { ...opts.chart, type: 'area' },
      series: [
        { name: 'Pemasukan', data: chartPayload()?.income || cashFlowIncome },
        { name: 'Pengeluaran', data: chartPayload()?.expense || cashFlowExpense },
      ],
      colors: [cssVar('--primary', '#219bf8'), cssVar('--accent-mid', '#49bbe9')],
      stroke: { curve: 'smooth', width: 2.5 },
      fill: {
        type: 'gradient',
        gradient: {
          shadeIntensity: 0.4,
          opacityFrom: 0.26,
          opacityTo: 0.02,
          stops: [0, 92, 100],
        },
      },
      legend: { ...opts.legend, show: true },
      xaxis: { ...opts.xaxis, categories: chartPayload()?.labels || cashFlowLabels, tickAmount: 6 },
      tooltip: {
        ...opts.tooltip,
        y: { formatter: (v) => rp(v) },
      },
    }
  },

  financeFlow() {
    return monthlyFlow('finance')
  },

  financeDonut() {
    return categoryDonut('finance')
  },

  ownerFlow() {
    return ownerFlowChart()
  },

  ownerDonut() {
    return categoryDonut('owner')
  },

  installations() {
    const opts = baseChart(260)
    return {
      ...opts,
      chart: { ...opts.chart, type: 'bar' },
      series: [{ name: 'Pemasangan', data: chartPayload()?.installValues || [42, 38, 51, 47, 56, 61, 58, 66, 72] }],
      plotOptions: {
        bar: { borderRadius: 4, borderRadiusApplication: 'end', columnWidth: '46%' },
      },
      xaxis: {
        ...opts.xaxis,
        categories: chartPayload()?.installLabels || ['Jan', 'Feb', 'Mar', 'Apr', 'Mei', 'Jun', 'Jul', 'Agu', 'Sep'],
      },
      yaxis: {
        ...opts.yaxis,
        labels: {
          style: { fontSize: '12px', colors: cssVar('--text-3', '#aba9a8') },
          formatter: (v) => Math.round(v),
        },
      },
      tooltip: {
        ...opts.tooltip,
        y: { formatter: (v) => `${v} pemasangan` },
      },
    }
  },
}

Alpine.data('apexChart', (kind) => ({
  chart: null,

  init() {
    const build = () => chartBuilders[kind]()
    this.chart = new ApexCharts(this.$el, build())
    this.chart.render()

    // Drop the placeholder once the draw animation has finished, so the shimmer does
    // not sit on top of a chart that is already there.
    this._skeletonTimer = setTimeout(() => {
      this.$el.dataset.ready = 'true'
    }, 500)

    this._onTheme = () => this.chart && this.chart.updateOptions(build(), false, true)
    window.addEventListener('theme-changed', this._onTheme)

    // Print styles force the light palette; the chart read the dark one when it was
    // built, so rebuild it for the sheet. beforeprint fires while print media applies.
    this._onPrint = () => this._onTheme()
    window.addEventListener('beforeprint', this._onPrint)
  },

  destroy() {
    window.removeEventListener('theme-changed', this._onTheme)
    window.removeEventListener('beforeprint', this._onPrint)
    clearTimeout(this._skeletonTimer)
    this.chart && this.chart.destroy()
  },
}))

/* ------------------------------------------------------------------ */
/* Employee multi-picker                                                */
/* ------------------------------------------------------------------ */
/* Wired with plain listeners rather than Alpine's event directives: the rows and their
   checkboxes are rendered by the server (so the form still works without JavaScript),
   and this only adds the search, the select-all control and the live count. */
function initEmployeePickers(root) {
  for (const picker of root.querySelectorAll('[data-employee-picker]')) {
    if (picker.dataset.pickerReady === 'true') continue
    const search = picker.querySelector('[data-picker-search]')
    const count = picker.querySelector('[data-picker-count]')
    const empty = picker.querySelector('[data-picker-empty]')
    const rows = [...picker.querySelectorAll('[data-employee]')]
    const boxes = [...picker.querySelectorAll('input[name="employee_ids"]')]

    const sync = () => {
      const checked = boxes.filter((box) => box.checked).length
      if (count) count.textContent = String(checked)
    }

    const filter = () => {
      const term = (search?.value || '').trim().toLowerCase()
      let shown = 0
      for (const row of rows) {
        const match = term === '' || (row.dataset.employee || '').includes(term)
        row.hidden = !match
        if (match) shown++
      }
      if (empty) empty.hidden = shown !== 0
    }

    // "Pilih semua" means everyone, not just the rows the search happens to show.
    for (const button of picker.querySelectorAll('[data-picker-all]')) {
      button.addEventListener('click', () => {
        const checked = button.dataset.pickerAll === 'true'
        for (const box of boxes) box.checked = checked
        sync()
      })
    }
    search?.addEventListener('input', filter)
    picker.addEventListener('change', (event) => {
      if (event.target?.name === 'employee_ids') sync()
    })

    picker.dataset.pickerReady = 'true'
    sync()
    filter()
  }
}

/* ------------------------------------------------------------------ */
/* Attendance: camera + offline queue (IndexedDB)                       */
/* ------------------------------------------------------------------ */
const IDB_NAME = 'ax-erp'
const IDB_STORE = 'attendance_queue'

function idbOpen() {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open(IDB_NAME, 1)
    request.onupgradeneeded = () => {
      const db = request.result
      if (!db.objectStoreNames.contains(IDB_STORE)) {
        db.createObjectStore(IDB_STORE, { keyPath: 'id', autoIncrement: true })
      }
    }
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => reject(request.error)
  })
}

async function queueAdd(entry) {
  const db = await idbOpen()
  return new Promise((resolve, reject) => {
    const tx = db.transaction(IDB_STORE, 'readwrite')
    tx.objectStore(IDB_STORE).add(entry)
    tx.oncomplete = () => resolve(true)
    tx.onerror = () => reject(tx.error)
  })
}

async function queueList() {
  const db = await idbOpen()
  return new Promise((resolve, reject) => {
    const tx = db.transaction(IDB_STORE, 'readonly')
    const request = tx.objectStore(IDB_STORE).getAll()
    request.onsuccess = () => resolve(request.result || [])
    request.onerror = () => reject(request.error)
  })
}

async function queueDelete(ids) {
  if (!ids || ids.length === 0) return
  const db = await idbOpen()
  return new Promise((resolve, reject) => {
    const tx = db.transaction(IDB_STORE, 'readwrite')
    const store = tx.objectStore(IDB_STORE)
    ids.forEach((id) => store.delete(id))
    tx.oncomplete = () => resolve(true)
    tx.onerror = () => reject(tx.error)
  })
}

Alpine.data('clockStation', () => ({
  online: navigator.onLine,
  cameraReady: false,
  cameraMessage: 'Kamera belum aktif',
  stream: null,
  preview: null,
  selfieBlob: null,
  position: null,
  positionLabel: 'Mengambil lokasi…',
  queueCount: 0,
  syncing: false,
  busy: false,
  message: '',
  messageTone: 'border-success/25 bg-success/10',
  selfieRequired: false,
  canOffline: false,
  hasOpen: false,
  token: '',

  init() {
    const dataset = this.$el.dataset
    this.selfieRequired = dataset.selfieRequired === 'true'
    this.canOffline = dataset.canOffline === 'true'
    this.hasOpen = dataset.hasOpen === 'true'
    this.token = dataset.token || ''

    window.addEventListener('online', () => {
      this.online = true
      this.flushQueue()
    })
    window.addEventListener('offline', () => {
      this.online = false
    })

    this.refreshQueue()
    this.locate()
    this.startCamera()

    // Anything queued while offline goes out as soon as the page opens online.
    if (this.online) {
      this.flushQueue()
    }
  },

  get canSubmit() {
    if (this.busy) return false
    if (this.selfieRequired && !this.preview) return false
    return true
  },

  async refreshQueue() {
    try {
      const entries = await queueList()
      this.queueCount = entries.length
    } catch (err) {
      this.queueCount = 0
    }
  },

  async startCamera() {
    if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
      this.cameraMessage = 'Perangkat ini tidak mendukung kamera. Gunakan ponsel atau webcam.'
      return
    }
    this.cameraMessage = 'Meminta izin kamera…'
    try {
      this.stream = await navigator.mediaDevices.getUserMedia({
        video: { facingMode: 'user', width: { ideal: 1280 } },
        audio: false,
      })
      if (this.$refs.video) {
        this.$refs.video.srcObject = this.stream
      }
      this.cameraReady = true
      this.cameraMessage = ''
    } catch (err) {
      this.cameraReady = false
      this.cameraMessage =
        'Kamera tidak bisa diakses (' + (err && err.name ? err.name : 'error') + '). Izinkan akses kamera lalu muat ulang halaman.'
    }
  },

  capture() {
    const video = this.$refs.video
    if (!video || !video.videoWidth) {
      this.cameraMessage = 'Kamera belum siap, tunggu sebentar lalu coba lagi.'
      return
    }
    const maxWidth = 1280
    const scale = Math.min(1, maxWidth / video.videoWidth)
    const canvas = document.createElement('canvas')
    canvas.width = Math.round(video.videoWidth * scale)
    canvas.height = Math.round(video.videoHeight * scale)
    canvas.getContext('2d').drawImage(video, 0, 0, canvas.width, canvas.height)

    this.preview = canvas.toDataURL('image/jpeg', 0.8)
    canvas.toBlob((blob) => {
      this.selfieBlob = blob
    }, 'image/jpeg', 0.8)

    if (this.stream) {
      this.stream.getTracks().forEach((track) => track.stop())
      this.stream = null
    }
    this.cameraReady = false
    this.cameraMessage = ''
  },

  retake() {
    this.preview = null
    this.selfieBlob = null
    this.startCamera()
  },

  locate() {
    if (!navigator.geolocation) {
      this.positionLabel = 'Lokasi tidak didukung perangkat'
      return
    }
    this.positionLabel = 'Mengambil lokasi…'
    navigator.geolocation.getCurrentPosition(
      (pos) => {
        this.position = {
          lat: Number(pos.coords.latitude.toFixed(6)),
          lng: Number(pos.coords.longitude.toFixed(6)),
          accuracy: pos.coords.accuracy ? Math.round(pos.coords.accuracy) : null,
        }
        this.positionLabel = 'Lokasi terbaca ±' + (this.position.accuracy || '?') + ' m'
      },
      (err) => {
        this.position = null
        this.positionLabel = 'Lokasi gagal dibaca' + (err && err.message ? ' (' + err.message + ')' : '')
      },
      { enableHighAccuracy: true, timeout: 12000, maximumAge: 30000 },
    )
  },

  showMessage(text, tone) {
    this.message = text
    this.messageTone =
      tone === 'danger'
        ? 'border-danger/25 bg-danger/10'
        : tone === 'warning'
          ? 'border-warning/25 bg-warning/10'
          : 'border-success/25 bg-success/10'
  },

  async submitClock(direction) {
    if (this.busy) return
    this.busy = true
    this.message = ''

    try {
      if (!navigator.onLine) {
        if (!this.canOffline) {
          throw new Error('Tidak ada koneksi internet. Coba lagi saat online.')
        }
        if (this.selfieRequired && !this.preview) {
          throw new Error('Selfie wajib diambil sebelum menyimpan absensi offline.')
        }
        await queueAdd({
          direction,
          captured_at: new Date().toISOString(),
          lat: this.position ? this.position.lat : null,
          lng: this.position ? this.position.lng : null,
          accuracy: this.position ? this.position.accuracy : null,
          selfie: this.preview,
          selfie_name: 'selfie-offline.jpg',
        })
        await this.refreshQueue()
        this.showMessage('Offline: absensi disimpan di perangkat dan akan terkirim otomatis.', 'warning')
        this.preview = null
        this.selfieBlob = null
        this.startCamera()
        return
      }

      const form = new FormData()
      form.append('direction', direction)
      form.append('captured_at', new Date().toISOString())
      if (this.position) {
        form.append('lat', String(this.position.lat))
        form.append('lng', String(this.position.lng))
        if (this.position.accuracy != null) form.append('accuracy', String(this.position.accuracy))
      }
      if (this.selfieBlob) {
        form.append('selfie', this.selfieBlob, 'selfie.jpg')
      }

      const response = await fetch('/attendance/clock', {
        method: 'POST',
        headers: { 'X-CSRF-Token': this.token },
        body: form,
      })
      const data = await response.json().catch(() => ({}))
      if (!response.ok || !data.ok) {
        throw new Error(data.message || 'Gagal menyimpan absensi.')
      }
      this.showMessage(data.message, 'success')
      setTimeout(() => window.location.reload(), 900)
    } catch (err) {
      this.showMessage(err.message || 'Gagal menyimpan absensi.', 'danger')
    } finally {
      this.busy = false
    }
  },

  async flushQueue() {
    if (this.syncing) return
    let entries = []
    try {
      entries = await queueList()
    } catch (err) {
      return
    }
    if (entries.length === 0) {
      this.refreshQueue()
      return
    }

    this.syncing = true
    try {
      const payload = {
        entries: entries.map((entry) => ({
          direction: entry.direction,
          captured_at: entry.captured_at,
          lat: entry.lat,
          lng: entry.lng,
          accuracy: entry.accuracy,
          selfie: entry.selfie,
          selfie_name: entry.selfie_name,
        })),
      }

      const response = await fetch('/attendance/sync', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': this.token },
        body: JSON.stringify(payload),
      })
      const data = await response.json().catch(() => ({}))
      if (!response.ok || !data.ok) {
        throw new Error(data.message || 'Sinkronisasi gagal.')
      }

      const doneIds = []
      const failures = []
      ;(data.results || []).forEach((result) => {
        const entry = entries[result.index]
        if (!entry) return
        if (result.ok) {
          doneIds.push(entry.id)
        } else {
          failures.push(result.message)
        }
      })

      await queueDelete(doneIds)
      await this.refreshQueue()

      if (doneIds.length > 0 && failures.length === 0) {
        this.showMessage(doneIds.length + ' absensi offline berhasil dikirim.', 'success')
        setTimeout(() => window.location.reload(), 900)
        return
      }
      if (failures.length > 0) {
        this.showMessage('Sebagian antrean gagal: ' + failures.join('; '), 'warning')
      }
    } catch (err) {
      this.showMessage(err.message || 'Sinkronisasi gagal.', 'danger')
    } finally {
      this.syncing = false
    }
  },
}))

/* ------------------------------------------------------------------ */
/* Customer picker (used by ticketing and sales orders)                  */
/* ------------------------------------------------------------------ */
Alpine.data('customerPicker', () => ({
  term: '',
  results: [],
  selected: null,
  searching: false,

  init() {
    const seed = this.$el.dataset.selected
    if (seed && seed !== '{}') {
      try {
        this.selected = JSON.parse(seed)
      } catch (e) {
        this.selected = null
      }
    }
  },

  async search() {
    const term = this.term.trim()
    if (term.length < 2) {
      this.results = []
      return
    }
    this.searching = true
    try {
      const response = await fetch('/api/customers/search?q=' + encodeURIComponent(term))
      const data = await response.json()
      this.results = data.results || []
    } catch (err) {
      this.results = []
    } finally {
      this.searching = false
    }
  },

  choose(hit) {
    this.selected = hit
    this.results = []
    this.term = ''
  },

  clear() {
    this.selected = null
  },
}))

/* ------------------------------------------------------------------ */
/* Payroll component value editor                                       */
/*                                                                      */
/* One input, chosen by the calculation type: a rupiah amount for fixed  */
/* components, a percentage for percent components. The unused input is  */
/* disabled so a stale value can never be submitted.                     */
/* ------------------------------------------------------------------ */
Alpine.data('payrollValue', () => ({
  calc: 'fixed',
  percentOf: 'base',
  amount: '',
  rate: '',
  componentID: '',
  components: [],

  init() {
    const data = this.$el.dataset
    if (data.components) {
      try {
        this.components = JSON.parse(data.components)
      } catch (e) {
        this.components = []
      }
    }
    if (data.calc) this.calc = data.calc
    if (data.percentOf) this.percentOf = data.percentOf
    if (data.amount && data.amount !== '0') this.amount = data.amount
    if (data.rate && data.rate !== '0') this.rate = data.rate
    if (data.componentId) this.componentID = data.componentId
  },

  onComponentChange() {
    const found = this.components.find((c) => String(c.id) === String(this.componentID))
    if (!found) return
    this.calc = found.calc || 'fixed'
    this.percentOf = found.percent_of || 'base'
    this.amount = found.amount ? String(found.amount) : ''
    this.rate = found.rate ? String(found.rate) : ''
  },

  get amountDigits() {
    return String(this.amount).replace(/[^0-9]/g, '')
  },

  get amountPreview() {
    if (!this.amountDigits) return 'Rp 0'
    return 'Rp ' + new Intl.NumberFormat('id-ID').format(Number(this.amountDigits))
  },

  get rateHelp() {
    return this.percentOf === 'gross'
      ? 'Persen dihitung dari bruto (gaji pokok + seluruh penerimaan).'
      : 'Persen dihitung dari gaji pokok karyawan.'
  },
}))

/* Keep the shell available offline (attendance first). */
if ('serviceWorker' in navigator) {
  window.addEventListener('load', () => {
    navigator.serviceWorker.register('/static/sw.js').catch(() => {
      /* offline shell is a progressive enhancement */
    })
  })
}

/* ------------------------------------------------------------------ */
/* Global search: customer matches plus links into the module lists     */
/* ------------------------------------------------------------------ */
Alpine.data('globalSearch', () => ({
  term: '',
  results: [],
  open: false,
  loading: false,
  _timer: null,

  init() {
    // The ⌘K badge promises a shortcut; make it real.
    this._onKey = (event) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        const input = document.getElementById('global-search')
        if (input) {
          input.focus()
          input.select()
        }
      }
    }
    window.addEventListener('keydown', this._onKey)
  },

  async lookup() {
    const term = this.term.trim()
    if (term.length < 2) {
      this.results = []
      this.open = false
      return
    }
    this.open = true
    this.loading = true
    try {
      const res = await fetch('/api/customers/search?limit=6&q=' + encodeURIComponent(term), {
        headers: { Accept: 'application/json' },
      })
      const payload = await res.json()
      this.results = payload && payload.results ? payload.results : []
    } catch (err) {
      this.results = []
    } finally {
      this.loading = false
    }
  },

  submit() {
    const term = this.term.trim()
    if (!term) return
    window.location = '/customers?q=' + encodeURIComponent(term)
  },

  clear() {
    this.open = false
  },
}))

initEmployeePickers(document)

Alpine.start()
