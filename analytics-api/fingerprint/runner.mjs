// Go supplies only ephemeral loopback bridge tokens to the shared worker.
// No credentials or upstream error bodies are returned; Go owns job leases.
import { readFileSync } from 'node:fs';
import { gunzipSync } from 'node:zlib';
import { createHash, randomUUID } from 'node:crypto';
import { pathToFileURL } from 'node:url';
import { createServer } from 'node:http';
import { resolve } from 'node:path';
import { generateChallenges } from './upstream/challenge-browser.js';
import { complete } from './upstream/detection.ts';
import { analyzeSharedOutputs, supportsSharedDetector } from './upstream/shared-detector.ts';
import { decodeDetector } from './upstream/detector-codec.ts';
import { COMPLETION_TIMEOUT_MS } from './upstream/completion-request.ts';
import { completeGemini } from './gemini.mjs';
import { fingerprintResponse, fingerprintRejectionMessage, fingerprintResponseFailure } from './response-errors.mjs';
import { parseNumbers } from './upstream/fingerprint-core.js';
import { provisionalProbabilities } from './provisional-probabilities.ts';

const dataRoot = process.env.FINGERPRINT_DATA_DIR;
const dataFile = name => dataRoot ? resolve(dataRoot, name) : new URL(name, import.meta.url);
const modelBytes = readFileSync(dataFile('models.json'));
const manifestBytes = readFileSync(dataFile('manifest.json'));
const referenceKey = createHash('sha256').update(modelBytes).update(manifestBytes).digest('hex');
const modelClasses = JSON.parse(modelBytes);
const protocols = JSON.parse(readFileSync(dataFile('protocols.json')));
export const models = Object.keys(modelClasses);
const manifest = JSON.parse(manifestBytes);
export function loadReference() {
  const load = name => {
    const raw = gunzipSync(readFileSync(dataFile(`data/${name}.gz`)), {maxOutputLength: 32 << 20});
    if (createHash('sha256').update(raw).digest('hex') !== manifest.files[`data/${name}`]) throw Error('reference_integrity');
    return name.endsWith('.bin') ? decodeDetector(raw) : JSON.parse(raw);
  };
  const bank = load('unified_bank.json'), detector = load('shared_detector.bin');
  if (!supportsSharedDetector(bank, detector)) throw Error('reference_incompatible');
  for (const entry of Object.values(modelClasses)) {
    if (!detector.model_ids.includes(entry.class_id)) throw Error('missing_reference_class');
  }
  return { bank, detector, limitToRequestedCount: manifest.catalog_builder_version >= 4 };
}
export function score(model, outputs, reference = loadReference()) {
  if (!models.includes(model)) throw Error('unsupported_model');
  const analysis = analyzeSharedOutputs(outputs, reference.bank, reference.detector, {
    allowPartial: true, limitToRequestedCount: reference.limitToRequestedCount,
  });
  const decision = analysis.decision ?? (analysis.results.length ? 'scored' : 'unscorable');
  // The probability is for the requested class, even when another ranks first.
  const target = modelClasses[model];
  const expectedIndex = analysis.results.findIndex(r => r.model === target.class_id);
  // Normalize against the whole bank before clipping the public candidate list.
  const estimates = decision === 'partial' ? provisionalProbabilities(analysis.results.map(r => r.score)) : null;
  return {
    model, status: decision === 'scored' ? (analysis.prediction === target.class_id ? 'match' : 'mismatch') : 'insufficient',
    decision,
    probability: analysis.results[expectedIndex]?.probability ?? null,
    ...(estimates ? {
      estimated_probability_scope: 'reference-closed-set',
      estimated_probability: estimates[expectedIndex] ?? null,
    } : {}),
    prediction: analysis.prediction, prediction_name: analysis.prediction_name,
    expected_class: target.class_name, expected_class_id: target.class_id,
    candidates: analysis.results.slice(0, 5).map((candidate, i) => estimates
      ? { ...candidate, estimated_probability: estimates[i] } : candidate),
    used_outputs: analysis.used_outputs, diagnostics: analysis.diagnostics,
    probability_scope: analysis.probability_scope ?? null,
    reference_commit: manifest.commit, base_sha256: reference.detector.base_sha256,
  };
}

// Protect the parent from arbitrarily large/error responses, including SSE.
function bounded(response) {
  if (!response.body) return response;
  let bytes = 0;
  return new Response(response.body.pipeThrough(new TransformStream({
    transform(chunk, controller) {
      bytes += chunk.byteLength;
      if (bytes > 2 * 1024 * 1024) throw Error('response_too_large');
      controller.enqueue(chunk);
    },
  })), { status: response.status, headers: response.headers });
}
// Persist numeric evidence only, never upstream text. Reconstructing a space
// separated numeric run is exactly equivalent for the unchanged scorer.
function resumable(config, format) {
  const r = config.resume;
  if (!r || r.version !== 1 || r.model !== config.model || r.format !== format || r.reference_key !== referenceKey || !Array.isArray(r.entries) || r.entries.length >= 3) return [];
  const ids = new Set(), lengths = new Set();
  for (const entry of r.entries) {
    const { numbers, expected_count, sample } = entry || {};
    if (!Array.isArray(numbers) || numbers.length > 8192 || !Number.isInteger(expected_count) || expected_count < 292 || expected_count > 332 || numbers.length < Math.max(80, Math.ceil(expected_count * .55)) || !numbers.every(n => Number.isInteger(n) && n >= 1 && n <= 355) ||
        sample?.state !== 'done' || typeof sample.request_id !== 'string' || !/^fingerprint-[a-zA-Z0-9-]{1,64}$/.test(sample.request_id) || ids.has(sample.request_id) || lengths.has(expected_count) || !Number.isSafeInteger(sample.duration_ms) || sample.duration_ms < 0) return [];
    ids.add(sample.request_id); lengths.add(expected_count);
  }
  return r.entries.map(e => ({numbers:[...e.numbers],expected_count:e.expected_count,sample:{request_id:e.sample.request_id,state:'done',duration_ms:e.sample.duration_ms,expected_count:e.expected_count}}));
}
export async function collect(config, transport, signal, checkpoint) {
  if (!models.includes(config.model)) throw Error('unsupported_model');
  const protocol = protocols[config.model];
  const format = config.format || ({chat:'openai',messages:'anthropic'}[protocol] ?? protocol);
  if (!['responses', 'anthropic', 'openai', 'gemini'].includes(format)) throw Error('unsupported_protocol');
  // Non-Responses targeting requires Go's authenticated gateway capability check.
  if (config.provider && format !== 'responses') throw Error('targeted_bridge_required');
  const retained = resumable(config, format), usedLengths = retained.map(e=>e.expected_count);
  // Generate a complete independent set, then take only the missing slots;
  // distinct lengths are maintained across every continuation of this round.
  const challenges = generateChallenges(3, usedLengths).slice(0, 3-retained.length);
  const outputs = retained.map(e=>({text:e.numbers.join(' '),expected_count:e.expected_count})), samples = retained.map(e=>e.sample);
  const started = Date.now();
  // Stored gateway URLs may use private HTTP; retain upstream URL validation
  // using HTTPS, then restore the trusted configuration's transport protocol.
  const base = new URL(config.base_url);
  if (!['http:', 'https:'].includes(base.protocol)) throw Error('invalid_base_url');
  const scheme = base.protocol; base.protocol = 'https:';
  for (const challenge of challenges) {
    signal?.throwIfAborted();
    const requestId = 'fingerprint-' + randomUUID(), at = Date.now();
    let stopRound = false;
    let responseStatus;
    try {
      const {effort,max_tokens} = modelClasses[config.model];
      const cfg = {baseUrl: base.href, apiKey: config.key, model: config.model, format, effort, stream: true, targeted: config.targeted === true || !!config.provider};
      const send = transport || (async (url, cfg, body, requestSignal) => {
        const destination = new URL(url); destination.protocol = scheme;
        const response = await fetch(destination, { method: 'POST', redirect: 'error', signal: signal ? AbortSignal.any([signal, requestSignal]) : requestSignal,
          headers: { ...(cfg.format === 'gemini' ? {'x-goog-api-key':cfg.apiKey} : cfg.format === 'anthropic' ? {'x-api-key':cfg.apiKey,'anthropic-version':'2023-06-01'} : {Authorization: `Bearer ${cfg.apiKey}`}), 'Content-Type': 'application/json', Accept: 'text/event-stream',
            'X-Request-ID': requestId, ...(config.provider ? { 'X-Uni-API-Provider': config.provider,
              ...(config.allow_unconfigured ? { 'X-Uni-API-Probe-Unconfigured-Model': 'true' } : {}) } : {}) },
          body: JSON.stringify(body) });
        return response;
      });
      const boundedSend = async (url, config, body, requestSignal) => {
        if (max_tokens !== undefined) {
          if (format === 'gemini') body.generationConfig.maxOutputTokens = max_tokens;
          else body[format === 'responses' ? 'max_output_tokens' : 'max_tokens'] = max_tokens;
        }
        const response = await send(url, config, body, requestSignal);
        responseStatus = response.status;
        return fingerprintResponse(bounded(response), cfg);
      };
      const timeout = AbortSignal.timeout(COMPLETION_TIMEOUT_MS);
      const requestSignal = signal ? AbortSignal.any([signal, timeout]) : timeout;
      const result = format === 'gemini'
        ? await completeGemini(cfg, challenge.prompt, boundedSend, requestSignal)
        : await complete(cfg, challenge.prompt, '', signal, undefined, boundedSend);
      const numbers = parseNumbers(result.text);
      if (numbers.length > 8192) throw Error('sample_too_large');
      const output = { text: result.text, expected_count: challenge.expected_count };
      const sample = { request_id: requestId, state: 'done', duration_ms: Date.now() - at, expected_count: challenge.expected_count };
      outputs.push(output); samples.push(sample);
      if (numbers.length >= Math.max(80, Math.ceil(challenge.expected_count*.55))) retained.push({numbers,expected_count:challenge.expected_count,sample});
    } catch (error) {
      signal?.throwIfAborted();
      const reason = fingerprintRejectionMessage(error.fingerprintCode);
      stopRound = !!reason;
      outputs.push({ text: '', expected_count: challenge.expected_count });
      samples.push({ request_id: requestId, state: 'error', duration_ms: Date.now() - at,
        expected_count: challenge.expected_count, http_status: Number.isInteger(error.httpStatus) ? error.httpStatus : responseStatus,
        // Do not persist arbitrary messages from an untrusted endpoint.
        ...(stopRound ? {error_code:error.fingerprintCode} : {}),
        message: reason || fingerprintResponseFailure(error.code ?? (format === 'gemini' ? error.message : undefined)) || '请求失败或输出不完整' });
    }
    // Checkpoint failure stops collection before another paid call. It must not
    // be mistaken for an upstream failure or cause a valid sample to be retried.
    if (checkpoint) await checkpoint({ model:config.model,outputs,samples,retained,format,checked_at:Math.floor(Date.now()/1000),duration_ms:Date.now()-started });
    if (stopRound) break;
  }
  return { model: config.model, outputs, samples, retained, format,checked_at: Math.floor(Date.now() / 1000), duration_ms: Date.now() - started };
}
export function scoreCollected(collected, reference = loadReference(), privateCheckpoint = false) {
  const started = Date.now();
  const result = score(collected.model, collected.outputs, reference);
  // Failed attempts remain in sample details, but must not hide a usable
  // partial ranking. Only a complete scored round can become match/mismatch.
  if (result.decision !== 'partial' && collected.samples.some(s => s.state === 'error')) { result.status = 'error'; result.probability = null; }
  const saved = privateCheckpoint && collected.retained?.length ? {version:1,model:collected.model,format:collected.format,reference_key:referenceKey,entries:collected.retained} : undefined;
  return { ...result, samples: collected.samples, error_detail_version: 1, checked_at: collected.checked_at, duration_ms: collected.duration_ms + Date.now() - started, ...(saved ? {_resume:saved} : {}) };
}
export async function detect(config, transport) {
  // Standalone detection validates before paid I/O. The shared server validates
  // once before listening and reuses its immutable reference for every job.
  const reference = loadReference();
  return scoreCollected(await collect(config, transport), reference);
}

// One immutable bank and one Node runtime serve concurrent collectors. Scoring
// runs synchronously on this event loop, so it never creates extra scoring heaps.
export async function serve() {
  const reference = loadReference(), token = randomUUID(), active = new Set();
  const server = createServer(async (req, res) => {
    if (req.method !== 'POST' || req.url !== '/detect' || req.headers.authorization !== `Bearer ${token}`) {
      res.writeHead(403).end(); return;
    }
    if (active.size >= 50) { res.writeHead(503).end(); return; }
    const controller = new AbortController();
    active.add(controller);
    req.on('aborted', () => controller.abort());
    res.on('close', () => { if (!res.writableFinished) controller.abort(); });
    try {
      let input = '';
      for await (const chunk of req) {
        input += chunk;
        if (input.length > 262144) throw Error('invalid_input');
      }
      const config = JSON.parse(input), base = new URL(config.base_url);
      // Only Go's authenticated ephemeral bridge is an allowed destination.
      if (base.protocol !== 'http:' || base.hostname !== '127.0.0.1' || base.username || base.password) throw Error('invalid_bridge');
      const checkpoint = async collected => {
        if (!config.checkpoint) return;
        const response = await fetch(new URL('/checkpoint',base),{method:'POST',redirect:'error',signal:controller.signal,
          headers:{Authorization:`Bearer ${config.key}`,'Content-Type':'application/json'},body:JSON.stringify(scoreCollected(collected,reference,true))});
        if (response.status !== 204) throw Error('checkpoint_failed');
      };
      const collected = await collect(config, undefined, controller.signal, checkpoint);
      controller.signal.throwIfAborted();
      const result = scoreCollected(collected, reference, true);
      res.writeHead(200, {'Content-Type':'application/json'}).end(JSON.stringify(result));
    } catch {
      if (!res.destroyed) res.writeHead(500).end('fingerprint_worker_failed');
    } finally { active.delete(controller); }
  });
  server.requestTimeout = 800_000;
  server.headersTimeout = 5_000;
  await new Promise((resolve, reject) => { server.once('error', reject); server.listen(0, '127.0.0.1', resolve); });
  process.stdout.write(JSON.stringify({port: server.address().port, token, reference_key: referenceKey}) + '\n');
  // Losing the owning Go process stops every probe; no job is replayed.
  process.stdin.resume();
  process.stdin.on('end', () => {
    for (const controller of active) controller.abort();
    server.close(); server.closeAllConnections();
  });
}
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    if (process.argv.includes('--serve')) {
      await serve();
    } else {
    let input = '';
    for await (const chunk of process.stdin) { input += chunk; if (input.length > 8 * 1024 * 1024) throw Error('invalid_input'); }
    const config = JSON.parse(input);
    let result;
    switch (config.operation) {
      case 'validate': loadReference(); result = { validated: true }; break;
      case 'collect': result = await collect(config); break;
      case 'score_collected': result = scoreCollected(config); break;
      case 'score': result = score(config.model, config.outputs); break;
      default: result = await detect(config);
    }
    process.stdout.write(JSON.stringify(result));
    }
  } catch {
    process.stderr.write('fingerprint_worker_failed\n'); process.exitCode = 1;
  }
}
