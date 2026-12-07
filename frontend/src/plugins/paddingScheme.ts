import RandomUtil from './randomUtil'

// Ported from s-ui-frontend 04f74172 + 310a464a (the AnyTLS padding switch).
//
// The AnyTLS library default padding scheme, line for line. Every
// installation ships with it, and the AnyTLS FAQ lists that shared scheme
// as a fingerprint of its own: the packet-size distribution is identical
// everywhere. The scheme is only ever a shape -- the server pushes it to
// clients at runtime -- so each installation can safely carry a variant.
export const DefaultPaddingScheme: string[] = [
  'stop=8',
  '0=30-30',
  '1=100-400',
  '2=400-500,c,500-1000,c,500-1000,c,500-1000,c,500-1000',
  '3=9-9,500-1000',
  '4=500-1000',
  '5=500-1000',
  '6=500-1000',
  '7=500-1000',
]

// How far a range bound may move from the default, in percent, and the
// largest bound a generated scheme may use. These are the generator's only
// tuning knobs; the tests assert the shape invariants, never these values,
// so retuning needs no test surgery.
const JitterPct = 20
export const MaxBound = 1400

function scaleBound(bound: number, pct: number): number {
  const scaled = Math.floor((bound * (100 + pct)) / 100)
  return Math.max(10, Math.round(scaled / 10) * 10)
}

function jitterBound(bound: number): number {
  return scaleBound(bound, RandomUtil.randomIntRange(-JitterPct, JitterPct))
}

function minRangeWidth(lo: number, hi: number): number {
  return Math.max(40, Math.floor((hi - lo) / 4))
}

function jitterRange(lo: number, hi: number): [number, number] {
  let newLo = jitterBound(lo)
  let newHi = jitterBound(hi)
  if (newHi > MaxBound) newHi = MaxBound
  // Keep a usable width: at least a quarter of the original, never under 40.
  const minWidth = minRangeWidth(lo, hi)
  if (newHi - newLo < minWidth) {
    newHi = newLo + minWidth
    if (newHi > MaxBound) {
      newHi = MaxBound
      newLo = newHi - minWidth
    }
  }
  return [newLo, newHi]
}

// Processes a single segment string (e.g., "100-400" or "c").
// If it's a jitter-able range, returns a new jittered range string.
// Otherwise, returns the original segment.
function processSegment(segment: string): string {
  const match = /^(\d+)-(\d+)$/.exec(segment)
  if (!match) return segment // Not a range (e.g., "c")

  const lo = Number(match[1])
  const hi = Number(match[2])
  if (lo === hi) return segment // Fixed range (e.g., "30-30")

  const [newLo, newHi] = jitterRange(lo, hi)
  return `${newLo}-${newHi}`
}

// Derive one installation's scheme from the default. The structure is
// preserved exactly -- same stop, same packet lines, same segment order,
// same check marks -- because the shape is what makes the traffic
// plausible. Only true ranges move. Fixed segments (30-30, 9-9) stay
// untouched; they are handshake-sized and are not where the fingerprint
// lives.
export function generatePaddingScheme(): string[] {
  return DefaultPaddingScheme.map((line) => {
    const [key, value] = line.split('=', 2)
    if (value === undefined || key === 'stop') {
      return line
    }
    const newSegments = value.split(',').map(processSegment)
    return `${key}=${newSegments.join(',')}`
  })
}

export function isDefaultPaddingScheme(lines?: string[]): boolean {
  if (!lines || lines.length !== DefaultPaddingScheme.length) {
    return false
  }
  return lines.every((line, index) => line === DefaultPaddingScheme[index])
}

function splitLine(line: string): [string, string | undefined] {
  const idx = line.indexOf('=')
  if (idx < 0) {
    return [line, undefined]
  }
  return [line.slice(0, idx), line.slice(idx + 1)]
}

// Whether a range could have come out of jitterRange for the default range
// defLo-defHi: bounds on the generator's 10-step grid, each inside its jitter
// window, or moved only by the cap and minimum-width corrections.
function isJitteredRange(lo: number, hi: number, defLo: number, defHi: number): boolean {
  if (lo % 10 !== 0 || hi % 10 !== 0) {
    return false
  }
  const minWidth = minRangeWidth(defLo, defHi)
  if (hi - lo < minWidth || hi > MaxBound) {
    return false
  }
  const inWindow = (value: number, bound: number) =>
    value >= scaleBound(bound, -JitterPct) && value <= scaleBound(bound, JitterPct)
  const loOK = inWindow(lo, defLo) || lo === MaxBound - minWidth
  const hiOK = inWindow(hi, defHi) || hi === MaxBound || hi === lo + minWidth
  return loOK && hiOK
}

// Whether a scheme could have come out of generatePaddingScheme: the
// default's shape exactly -- same lines, same keys, same segments, same
// check marks, same fixed sizes -- with only the true ranges moved, each
// within the generator's jitter window. A scheme that breaks the shape or
// moves a range further was written or edited by hand.
export function isGeneratedPaddingScheme(lines?: string[]): boolean {
  if (!lines || lines.length !== DefaultPaddingScheme.length) {
    return false
  }
  return lines.every((line, index) => {
    const [key, value] = splitLine(line)
    const [defKey, defValue] = splitLine(DefaultPaddingScheme[index])
    if (key !== defKey || value === undefined || defValue === undefined) {
      return false
    }
    if (defKey === 'stop') {
      return line === DefaultPaddingScheme[index]
    }
    const segments = value.split(',')
    const defSegments = defValue.split(',')
    if (segments.length !== defSegments.length) {
      return false
    }
    return segments.every((segment, segIndex) => {
      const def = /^(\d+)-(\d+)$/.exec(defSegments[segIndex])
      if (!def || def[1] === def[2]) {
        return segment === defSegments[segIndex]
      }
      const match = /^(\d+)-(\d+)$/.exec(segment)
      if (!match) {
        return false
      }
      return isJitteredRange(Number(match[1]), Number(match[2]), Number(def[1]), Number(def[2]))
    })
  })
}

// Which side of the form's Default / Random / Custom switch a scheme
// belongs to. An empty field is the default side: leaving the scheme
// empty means the core default, and it keeps following the library when
// the library's default changes, so empty must never read as "random".
// A scheme in the generator's shape reads as "random"; anything else was
// written or edited by hand and reads as "custom".
export function paddingSchemeMode(lines?: string[]): 'default' | 'random' | 'custom' {
  if (!lines || lines.join('').trim() === '') {
    return 'default'
  }
  if (isDefaultPaddingScheme(lines)) {
    return 'default'
  }
  return isGeneratedPaddingScheme(lines) ? 'random' : 'custom'
}
