// Load/concurrency test PaySim (T4.3) — k6, lewat HTTP ke server sungguhan (seluruh tumpukan:
// middleware, Idempotency di Redis, pool koneksi produksi, deadline request).
//
// LULUS/GAGAL = INVARIAN UANG, bukan "semua 201": tiap skenario punya hasil yang bisa dihitung
// pasti (mis. hot-spot WAJIB 70×201 + 30×422). Latensi hanya observasi (bergantung mesin).
// Rekonsiliasi ledger ⇔ saldo di level SQL dijalankan scripts/loadtest.sh setelah k6.
//
// Prasyarat server: ENABLE_SIMULATED_TOPUP=true (dana fixture) dan RATE_LIMIT_ENABLED=false
// (100 aksi serentak satu user memang melampaui limit produksi). Dicek di setup().
//
//   k6 run -e BASE_URL=http://localhost:8080 -e RUN_ID=abc loadtest/paysim.js
//   (atau: make loadtest)

import http from 'k6/http';
import { check, fail } from 'k6';
import { Counter } from 'k6/metrics';
import exec from 'k6/execution';

const BASE = (__ENV.BASE_URL || 'http://localhost:8080') + '/api';
const RUN = __ENV.RUN_ID || Math.random().toString(16).slice(2, 10);
const PASSWORD = 'LoadTest12345';
const N = 100; // aksi serentak per skenario kebenaran (DoD PRD: 50–100)
const POOL = 100; // user pembeli / penerima (S4, S6, S7)

// Satu counter: status HTTP per skenario. Threshold di bawah = hasil yang WAJIB terjadi.
const outcomes = new Counter('outcomes');

// Skenario dijalankan berurutan (startTime). shared-iterations dengan vus = iterations →
// setiap VU mengirim tepat satu request hampir bersamaan (kontensi maksimal).
const burst = (fn, startTime) => ({
  executor: 'shared-iterations', exec: fn, vus: N, iterations: N, startTime, maxDuration: '15s',
});

export const options = {
  setupTimeout: '5m',
  teardownTimeout: '2m',
  summaryTrendStats: ['avg', 'med', 'p(90)', 'p(95)', 'p(99)', 'max'],
  scenarios: {
    s1_hotspot: burst('hotspot', '0s'),
    s2_crossing: burst('crossing', '16s'),
    s3_retry_storm: burst('retryStorm', '32s'),
    s4_checkout_storm: burst('checkoutStorm', '48s'),
    s5_refund_storm: burst('refundStorm', '64s'),
    s6_refund_many: burst('refundMany', '80s'),
    s7_throughput: { executor: 'constant-vus', exec: 'throughput', vus: 50, duration: '20s', startTime: '96s' },
  },
  thresholds: {
    // S1: saldo untuk tepat 70 transfer → 70 sukses, sisanya ditolak saldo kurang.
    'outcomes{scenario:s1_hotspot,code:201}': ['count==70'],
    'outcomes{scenario:s1_hotspot,code:INSUFFICIENT_BALANCE}': ['count==30'],
    // S2: arah berlawanan pada pasangan wallet sama → semua sukses, tanpa deadlock.
    'outcomes{scenario:s2_crossing,code:201}': ['count==100'],
    // S3: key sama → hasil yang sama (201, asli atau replay) atau 409 selagi diproses.
    'outcomes{scenario:s3_retry_storm,code:201}': ['count>=1'],
    // S4: satu invoice, 100 pembayar → tepat satu yang membayar.
    'outcomes{scenario:s4_checkout_storm,code:201}': ['count==1'],
    'outcomes{scenario:s4_checkout_storm,code:PAYMENT_ALREADY_PAID}': ['count==99'],
    // S5: satu invoice, 100 refund (key berbeda) → tepat satu refund.
    'outcomes{scenario:s5_refund_storm,code:201:succeeded}': ['count==1'],
    'outcomes{scenario:s5_refund_storm,code:PAYMENT_ALREADY_REFUNDED}': ['count==99'],
    // S6: 100 invoice berbeda satu merchant → semua refund sukses.
    'outcomes{scenario:s6_refund_many,code:201:succeeded}': ['count==100'],
    // S7: beban tersebar 20 dtk — semua sukses (expected:no di bawah); jumlah = throughput.
    'outcomes{scenario:s7_throughput,code:201}': ['count>0'],
    // Semua skenario: status di luar yang diharapkan (5xx, 429, deadlock → 500/503, dll.) = gagal.
    'outcomes{expected:no}': ['count==0'],
    // Invarian saldo dicek teardown (lewat API) — semuanya wajib benar.
    'checks{kind:invariant}': ['rate==1'],
    // OBSERVASI, bukan gerbang: batas = deadline request server (10 dtk), hanya agar latensi per
    // skenario tampil di ringkasan.
    ...Object.fromEntries(['s1_hotspot', 's2_crossing', 's3_retry_storm', 's4_checkout_storm', 's5_refund_storm', 's6_refund_many', 's7_throughput']
      .map((sc) => [`http_req_duration{scenario:${sc}}`, ['p(99)<10000']])),
  },
};

// Status yang sah per skenario; selain ini dihitung expected:no.
const EXPECTED = {
  s1_hotspot: ['201', 'INSUFFICIENT_BALANCE'],
  s2_crossing: ['201'],
  s3_retry_storm: ['201', 'IDEMPOTENCY_IN_PROGRESS'],
  s4_checkout_storm: ['201', 'PAYMENT_ALREADY_PAID'],
  // Refund 201 dicatat beserta status objek refund: 201 `failed` (mis. saldo merchant kurang)
  // adalah refund yang tercatat tetapi gagal — bukan hasil yang diharapkan di sini.
  s5_refund_storm: ['201:succeeded', 'PAYMENT_ALREADY_REFUNDED'],
  s6_refund_many: ['201:succeeded'],
  s7_throughput: ['201'],
};

// ---------- HTTP helper ----------

const json = (body) => JSON.stringify(body);
const uuid = () => crypto.randomUUID();

function req(method, path, { body, token, key, tags } = {}) {
  const headers = { 'Content-Type': 'application/json' };
  if (token) headers.Authorization = `Bearer ${token}`;
  if (key) headers['Idempotency-Key'] = key;
  return http.request(method, BASE + path, body === undefined ? null : json(body), {
    headers, tags: { name: tags || path }, timeout: '30s',
  });
}

// record: catat hasil (201 / kode error) per skenario, tandai yang tidak diharapkan.
function record(res) {
  const scenario = exec.scenario.name;
  let code = String(res.status);
  if (res.status === 201 && scenario.includes('refund')) {
    code += `:${res.json('data.status')}`;
  } else if (res.status >= 400) {
    try { code = res.json('error.code') || code; } catch (_) { /* body bukan JSON */ }
  }
  const ok = EXPECTED[scenario].includes(code);
  outcomes.add(1, { code, expected: ok ? 'yes' : 'no' });
  if (!ok) console.error(`${scenario}: hasil tak terduga ${res.status} ${res.body}`);
  return res;
}

function must(res, status, what) {
  if (res.status !== status) fail(`setup ${what}: status ${res.status} body=${res.body}`);
  return res;
}

// ---------- fixture (setup) ----------

function newUser(label) {
  const email = `lt-${RUN}-${label}@loadtest.paysim`;
  must(req('POST', '/auth/register', { body: { email, password: PASSWORD } }), 201, `register ${label}`);
  const token = must(req('POST', '/auth/login', { body: { email, password: PASSWORD } }), 200, `login ${label}`).json('access_token');
  const wallet = must(req('GET', '/wallet/balance', { token }), 200, `balance ${label}`).json('data.wallet_id');
  return { email, token, wallet };
}

function fund(user, amount) {
  must(req('POST', '/wallet/topup/simulated', { body: { amount }, token: user.token, key: uuid() }), 201, `topup ${user.email}`);
}

function newMerchant(label) {
  const email = `lt-${RUN}-${label}@loadtest.paysim`;
  const res = must(req('POST', '/auth/register/merchant', {
    // Port 9 (discard) di loopback: webhook outbox gagal cepat → retry, tidak keluar ke internet.
    body: { email, password: PASSWORD, business_name: `LoadTest ${label}`, callback_url: 'http://127.0.0.1:9/paysim-loadtest' },
  }), 201, `register merchant ${label}`);
  const token = must(req('POST', '/auth/login', { body: { email, password: PASSWORD } }), 200, `login ${label}`).json('access_token');
  return { email, token, apiKey: res.json('api_key') };
}

function newInvoice(merchant, amount) {
  return must(req('POST', '/payments', { body: { amount, description: `loadtest ${RUN}` }, token: merchant.apiKey, key: uuid() }),
    201, 'create invoice').json('data.payment_id');
}

function pay(user, paymentID) {
  must(req('POST', `/payments/${paymentID}/pay`, { token: user.token, key: uuid() }), 201, 'checkout');
}

export function setup() {
  const cfg = must(req('GET', '/config'), 200, 'config');
  if (!cfg.json('data.features.simulated_topup')) fail('server wajib ENABLE_SIMULATED_TOPUP=true (dana fixture)');
  const probe = req('POST', '/auth/login', { body: { email: 'probe@loadtest.paysim', password: 'x' } });
  if (probe.headers['Ratelimit-Policy']) fail('server wajib RATE_LIMIT_ENABLED=false (ditemukan header RateLimit-Policy)');

  console.log(`RUN_ID=${RUN}: menyiapkan fixture…`);
  // S1: saldo tepat untuk 70 × 1000.50.
  const hotFrom = newUser('hot-from'); const hotTo = newUser('hot-to');
  fund(hotFrom, '70035');
  // S2: dua wallet, transfer bersilangan.
  const crossA = newUser('cross-a'); const crossB = newUser('cross-b');
  fund(crossA, '100000'); fund(crossB, '100000');
  // S3: satu key untuk semua VU.
  const retryFrom = newUser('retry-from'); const retryTo = newUser('retry-to');
  fund(retryFrom, '50000');
  // Pool pembeli: masing-masing cukup untuk invoice S4 (25.000) + satu invoice S6 (10.000).
  const pool = [];
  for (let i = 0; i < POOL; i++) { const u = newUser(`pool-${i}`); fund(u, '35000'); pool.push(u); }
  // S4/S5: satu invoice, dibayar badai S4 lalu di-refund badai S5.
  const m1 = newMerchant('m1');
  const stormInvoice = newInvoice(m1, '25000.00');
  // S6: 100 invoice merchant M2, masing-masing dibayar satu user pool (berurutan, di setup).
  const m2 = newMerchant('m2');
  const many = [];
  for (let i = 0; i < N; i++) { const id = newInvoice(m2, '10000.00'); pay(pool[i], id); many.push(id); }
  console.log('fixture siap');

  return {
    hotFrom, hotTo, crossA, crossB, retryFrom, retryTo, retryKey: uuid(), pool, m1, m2, stormInvoice, many,
  };
}

// ---------- skenario ----------

const iter = () => exec.scenario.iterationInTest; // 0..N-1, unik per request dalam skenario

export function hotspot(d) {
  record(req('POST', '/wallet/transfer', { token: d.hotFrom.token, key: uuid(), body: { to_wallet_id: d.hotTo.wallet, amount: '1000.50' }, tags: 'transfer' }));
}

export function crossing(d) {
  const [from, to, amount] = iter() % 2 === 0 ? [d.crossA, d.crossB, '700.25'] : [d.crossB, d.crossA, '300.75'];
  record(req('POST', '/wallet/transfer', { token: from.token, key: uuid(), body: { to_wallet_id: to.wallet, amount }, tags: 'transfer' }));
}

export function retryStorm(d) {
  record(req('POST', '/wallet/transfer', { token: d.retryFrom.token, key: d.retryKey, body: { to_wallet_id: d.retryTo.wallet, amount: '12345.67' }, tags: 'transfer' }));
}

export function checkoutStorm(d) {
  record(req('POST', `/payments/${d.stormInvoice}/pay`, { token: d.pool[iter()].token, key: uuid(), tags: 'checkout' }));
}

export function refundStorm(d) {
  record(req('POST', `/payments/${d.stormInvoice}/refund`, { token: d.m1.apiKey, key: uuid(), body: { reason: 'loadtest' }, tags: 'refund' }));
}

export function refundMany(d) {
  record(req('POST', `/payments/${d.many[iter()]}/refund`, { token: d.m2.apiKey, key: uuid(), tags: 'refund' }));
}

// S7: VU i memindahkan 1.00 bolak-balik antara pool[i] dan pool[i+50] — beban tersebar tanpa
// kontensi lock antar VU; jumlah saldo pasangan tetap.
export function throughput(d) {
  const vu = (exec.vu.idInTest - 1) % 50;
  const flip = exec.vu.iterationInScenario % 2 === 0;
  const [from, to] = flip ? [d.pool[vu], d.pool[vu + 50]] : [d.pool[vu + 50], d.pool[vu]];
  record(req('POST', '/wallet/transfer', { token: from.token, key: uuid(), body: { to_wallet_id: to.wallet, amount: '1.00' }, tags: 'transfer' }));
}

// ---------- invarian (teardown, lewat API) ----------

const cents = (s) => { const [i, f = '0'] = s.split('.'); return Number(i) * 100 + Number(f.padEnd(2, '0')); };
const balanceOf = (u) => cents(req('GET', '/wallet/balance', { token: u.token }).json('data.balance'));
const merchantBalance = (m) => cents(req('GET', '/merchant/profile', { token: m.token }).json('data.balance'));

function invariant(name, got, want) {
  const ok = check(null, { [name]: () => got === want }, { kind: 'invariant' });
  if (!ok) console.error(`INVARIAN GAGAL ${name}: ${got / 100} ≠ ${want / 100}`);
}

export function teardown(d) {
  invariant('S1 pengirim hot-spot habis tepat 0.00', balanceOf(d.hotFrom), 0);
  invariant('S1 penerima hot-spot = 70 × 1000.50', balanceOf(d.hotTo), 7003500);
  invariant('S2 wallet A = 100000 − 50×700.25 + 50×300.75', balanceOf(d.crossA), 8002500);
  invariant('S2 wallet B = 100000 + 50×700.25 − 50×300.75', balanceOf(d.crossB), 11997500);
  invariant('S3 retry badai: pengirim didebit tepat sekali', balanceOf(d.retryFrom), 5000000 - 1234567);
  invariant('S3 retry badai: penerima dikredit tepat sekali', balanceOf(d.retryTo), 1234567);
  invariant('S4+S5 merchant M1 kembali 0 (bayar sekali, refund sekali)', merchantBalance(d.m1), 0);
  invariant('S6 merchant M2 = 0 setelah 100 refund', merchantBalance(d.m2), 0);
  // Pool: S4 dibayar lalu di-refund, S6 dibayar lalu di-refund, S7 hanya memindahkan dalam pool
  // → total uang pool tetap 100 × 35.000 dan tidak ada saldo negatif.
  let total = 0; let negative = 0;
  for (const u of d.pool) { const b = balanceOf(u); total += b; if (b < 0) negative++; }
  invariant('Pool: total uang tetap 100 × 35000', total, POOL * 3500000);
  invariant('Pool: tidak ada saldo negatif', negative, 0);
  console.log(`RUN_ID=${RUN} selesai`);
}
