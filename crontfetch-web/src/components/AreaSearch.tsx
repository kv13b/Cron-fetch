import { useEffect, useId, useRef, useState } from 'react'
import { findArea, suggestAreas } from '../services/nearbyService'
import type { Area, AreaSuggestion } from '../services/nearbyService'

const SUGGEST_DELAY_MS = 250
const MIN_SUGGEST_LENGTH = 2

interface AreaSearchProps {
  token: string | null
  // The area in use, shown while the user isn't searching.
  current: string
  // Suggestions around here come first.
  near: [number, number] | null
  onPick: (area: Area) => void
  onUseBrowser: () => void
  onPickOnMap: () => void
}

interface Option {
  key: string
  icon: string
  title: string
  detail?: string
  // Resolves to false to keep the list open.
  choose: () => void | Promise<boolean>
}

// Search box for the user's own area, with suggestions while they type. The
// first suggestion is highlighted, so Enter picks what the user can see.
function AreaSearch({ token, current, near, onPick, onUseBrowser, onPickOnMap }: AreaSearchProps) {
  const listId = useId()
  const inputRef = useRef<HTMLInputElement>(null)
  const [open, setOpen] = useState(false)
  const [text, setText] = useState('')
  const [active, setActive] = useState(-1)
  const [found, setFound] = useState<{ query: string; areas: AreaSuggestion[] }>({ query: '', areas: [] })
  const [finding, setFinding] = useState(false)
  const [problem, setProblem] = useState<string | null>(null)

  const query = text.trim()
  const canSuggest = query.length >= MIN_SUGGEST_LENGTH
  const loaded = found.query === query

  useEffect(() => {
    if (!canSuggest) return
    let cancelled = false
    const show = (areas: AreaSuggestion[]) => !cancelled && setFound({ query, areas })
    const timer = setTimeout(() => {
      // No suggestions is fine: the typed text can still be looked up.
      suggestAreas(token, query, near).then(show, () => show([]))
    }, SUGGEST_DELAY_MS)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
  }, [canSuggest, query, token, near])

  // Leaving the box closes the list and resets the text (see onBlur).
  const run = async (option: Option) => {
    if ((await option.choose()) !== false) inputRef.current?.blur()
  }

  const lookUp = async () => {
    setFinding(true)
    try {
      onPick(await findArea(token, query))
      return true
    } catch (e) {
      setProblem(e instanceof Error ? e.message : 'Could not find that place')
      setActive(-1)
      return false
    } finally {
      setFinding(false)
    }
  }

  // Until the new suggestions arrive, keep the old ones that still fit.
  const areas = canSuggest
    ? found.areas.filter((a) => loaded || a.name.toLowerCase().startsWith(query.toLowerCase()))
    : []

  const options: Option[] =
    query && !problem
      ? [
          ...areas.map((a) => ({
            key: `${a.lat},${a.lng}`,
            icon: '📍',
            title: a.name,
            detail: a.region,
            choose: () => onPick({ name: [a.name, a.region].filter(Boolean).join(', '), lat: a.lat, lng: a.lng }),
          })),
          {
            key: 'text',
            icon: '🔍',
            title: finding ? `Finding “${query}”…` : `Search for “${query}”`,
            detail: 'Full address, landmark or PIN code',
            choose: lookUp,
          },
        ]
      : [
          {
            key: 'browser',
            icon: '🎯',
            title: 'Use my current location',
            detail: 'From your browser',
            choose: onUseBrowser,
          },
          {
            key: 'map',
            icon: '🗺️',
            title: 'Pick on the map',
            detail: 'Click where you are',
            choose: onPickOnMap,
          },
        ]

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (finding) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      const step = e.key === 'ArrowDown' ? 1 : -1
      setActive(active < 0 && step < 0 ? options.length - 1 : (active + step + options.length) % options.length)
    } else if (e.key === 'Enter') {
      e.preventDefault()
      if (options[active]) run(options[active])
    } else if (e.key === 'Escape') {
      inputRef.current?.blur()
    }
  }

  return (
    <div className="area-search">
      <input
        ref={inputRef}
        type="search"
        className="input"
        role="combobox"
        aria-label="Your area"
        aria-autocomplete="list"
        aria-expanded={open}
        aria-controls={listId}
        aria-activedescendant={open && active >= 0 ? `${listId}-${active}` : undefined}
        autoComplete="off"
        enterKeyHint="search"
        placeholder={current || 'Search your town or area, e.g. Udupi'}
        value={open ? text : current}
        readOnly={finding}
        onFocus={() => {
          setOpen(true)
          setActive(-1)
          setProblem(null)
        }}
        onBlur={() => {
          setOpen(false)
          setText('')
        }}
        onChange={(e) => {
          setText(e.target.value)
          setActive(e.target.value.trim() ? 0 : -1)
          setProblem(null)
        }}
        onKeyDown={onKeyDown}
      />

      {open && (
        // Keeps the focus in the box, so a click isn't lost to the list closing.
        <div className="area-search__panel" onMouseDown={(e) => e.preventDefault()}>
          {problem && (
            <p className="alert alert--error" role="alert">
              {problem}
            </p>
          )}
          {canSuggest && !loaded && areas.length === 0 && <p className="area-search__hint">Looking for places…</p>}
          <ul id={listId} role="listbox" aria-label="Places">
            {options.map((o, i) => (
              <li
                key={o.key}
                id={`${listId}-${i}`}
                role="option"
                aria-selected={i === active}
                className="area-search__option"
                onMouseMove={() => setActive(i)}
                onClick={() => !finding && run(o)}
              >
                <span aria-hidden="true">{o.icon}</span>
                <span className="area-search__text">
                  <strong>{o.title}</strong>
                  {o.detail && <span className="form-hint">{o.detail}</span>}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  )
}

export default AreaSearch
