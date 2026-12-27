import {
  detectLinks,
  findCodeRanges,
  findMarkdownLinkRanges,
  isInsideCode,
  rangesOverlap,
} from './linkify'

/**
 * Plain-text research references for markdown preprocessing.
 *
 * Rewrites research references into mention links that the readonly renderer
 * resolves against the project that owns the content:
 *
 *   node 4c59f621-4e8a-45b7-a4a2-dc1a958018d5       → mention://node/<id>
 *   consensus 4c59f621-4e8a-45b7-a4a2-dc1a958018d5  → mention://consensus/<id>
 *   consensus 4c59f621                              → mention://consensus/<prefix>
 *   status report v3 / status report S3             → mention://report/status/3
 *   final report v3                                 → mention://report/final/3
 *
 * The visible label is always the exact source text, so an unresolved
 * reference can fall back to what the author typed. Like the issue identifier
 * pass, this module is PURE: it only detects candidates. Whether a candidate
 * names a record the viewer can open is decided in the views layer, inside a
 * known project, and a miss renders as plain text.
 *
 * A bare report version is deliberately not accepted ("final report 3 weeks
 * late"): the kind word and a `v`/`S` version marker must both be present, so
 * `status report v3` and `final report v3` never collide.
 */

const UUID = '[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}'
const SHORT_ID = '[0-9a-fA-F]{8}'

const NODE_RE = new RegExp(`(?<![A-Za-z0-9_-])[Nn]ode:? (${UUID})(?![A-Za-z0-9_-])`, 'g')

// `consensus <uuid>`, `consensus entry <uuid>`, `consensus: <uuid>`, or the
// 8-character short id the UI prints next to each entry.
const CONSENSUS_RE = new RegExp(
  `(?<![A-Za-z0-9_-])[Cc]onsensus(?: [Ee]ntry)?:? (${UUID}|${SHORT_ID})(?![A-Za-z0-9_-])`,
  'g',
)

// `status report v3`, `status report S3`, `final report v3`.
const REPORT_RE =
  /(?<![A-Za-z0-9_-])(?:([Ss]tatus) [Rr]eport [vVsS]|([Ff]inal) [Rr]eport [vV])(\d{1,9})(?![A-Za-z0-9_-])/g

export type ResearchReference =
  | { kind: 'node'; id: string }
  | { kind: 'consensus'; id: string }
  | { kind: 'report'; reportKind: 'status' | 'final'; version: number }

const NODE_HREF = new RegExp(`^mention://node/(${UUID})$`)
const CONSENSUS_HREF = /^mention:\/\/consensus\/([0-9a-f]{8}(?:-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})?)$/
const REPORT_HREF = /^mention:\/\/report\/(status|final)\/([1-9]\d{0,8})$/

/** Parse a research mention href. */
export function parseResearchReferenceHref(href: string): ResearchReference | null {
  const node = href.match(NODE_HREF)
  if (node?.[1]) return { kind: 'node', id: node[1].toLowerCase() }
  const consensus = href.match(CONSENSUS_HREF)
  if (consensus?.[1]) return { kind: 'consensus', id: consensus[1] }
  const report = href.match(REPORT_HREF)
  if (report?.[1] && report[2]) {
    return {
      kind: 'report',
      reportKind: report[1] === 'final' ? 'final' : 'status',
      version: Number(report[2]),
    }
  }
  return null
}

type Candidate = { start: number; end: number; href: string }

function collect(re: RegExp, text: string, toHref: (m: RegExpExecArray) => string | null): Candidate[] {
  const out: Candidate[] = []
  re.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = re.exec(text)) !== null) {
    const href = toHref(match)
    if (href) out.push({ start: match.index, end: match.index + match[0].length, href })
  }
  return out
}

/**
 * Rewrite plain-text research references into mention links.
 * Runs before `preprocessLinks`, so later passes treat the rewritten spans as
 * existing links. Code, math, existing links and detected URLs/paths are left
 * alone, as are tokens glued into a dotted name or a path.
 */
export function preprocessResearchReferences(text: string): string {
  if (!/[Nn]ode|[Cc]onsensus|[Rr]eport/.test(text)) return text

  const candidates = [
    ...collect(NODE_RE, text, (m) => (m[1] ? `mention://node/${m[1].toLowerCase()}` : null)),
    ...collect(CONSENSUS_RE, text, (m) => (m[1] ? `mention://consensus/${m[1].toLowerCase()}` : null)),
    ...collect(REPORT_RE, text, (m) => {
      const kind = m[1] ? 'status' : m[2] ? 'final' : null
      const version = Number(m[3])
      if (!kind || !Number.isSafeInteger(version) || version < 1) return null
      return `mention://report/${kind}/${version}`
    }),
  ].sort((a, b) => a.start - b.start)
  if (candidates.length === 0) return text

  const codeRanges = findCodeRanges(text)
  const linkRanges = findMarkdownLinkRanges(text)
  const detectedLinks = detectLinks(text)

  let result = ''
  let lastIndex = 0
  for (const candidate of candidates) {
    const { start, end, href } = candidate
    if (start < lastIndex) continue
    if (isInsideCode(start, codeRanges)) continue
    if (linkRanges.some((r) => rangesOverlap(candidate, r))) continue
    if (detectedLinks.some((l) => rangesOverlap(candidate, l))) continue
    const after = text[end]
    if (after === '.' && /[A-Za-z0-9]/.test(text[end + 1] ?? '')) continue
    if (after === '/' || text[start - 1] === '/' || text[start - 1] === '.') continue

    result += text.slice(lastIndex, start)
    result += `[${text.slice(start, end)}](${href})`
    lastIndex = end
  }

  if (lastIndex === 0) return text
  return result + text.slice(lastIndex)
}
