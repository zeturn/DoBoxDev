import { useState, type PointerEvent } from 'react'
import { readPreference, writePreference } from './session'

interface Bounds { min: number; max: number; defaultSize: number }

export function usePaneSize(key: string, limits: Bounds) {
  const clamp = (value: number) => Math.max(limits.min, Math.min(limits.max, Number.isFinite(value) ? value : limits.defaultSize))
  const [size, setSize] = useState(() => clamp(readPreference('pane.' + key, limits.defaultSize)))
  return {
    size, limits, set(value: number) {
      const checked = clamp(value)
      setSize(checked)
      writePreference('pane.' + key, checked)
    },
  }
}

export function ResizeHandle({ label, axis, direction, pane }: {
  label: string
  axis: 'x' | 'y'
  direction: 1 | -1
  pane: ReturnType<typeof usePaneSize>
}) {
  const [dragging, setDragging] = useState(false)
  const vertical = axis === 'x'
  const start = (event: PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0) return
    event.preventDefault()
    event.currentTarget.focus()
    event.currentTarget.setPointerCapture(event.pointerId)
    event.currentTarget.dataset.start = String(vertical ? event.clientX : event.clientY)
    const paneElement = direction === 1 ? event.currentTarget.previousElementSibling : event.currentTarget.nextElementSibling
    const rect = paneElement?.getBoundingClientRect()
    event.currentTarget.dataset.size = String(rect ? (vertical ? rect.width : rect.height) : pane.size)
    setDragging(true)
  }
  return <div className="ws-resize" data-axis={axis} data-dragging={dragging} role="separator" aria-label={label}
    aria-orientation={vertical ? 'vertical' : 'horizontal'} aria-valuemin={pane.limits.min} aria-valuemax={pane.limits.max}
    aria-valuenow={pane.size} tabIndex={0} onPointerDown={start}
    onPointerMove={event => {
      if (!event.currentTarget.hasPointerCapture(event.pointerId)) return
      const coordinate = vertical ? event.clientX : event.clientY
      pane.set(Number(event.currentTarget.dataset.size) + direction * (coordinate - Number(event.currentTarget.dataset.start)))
    }}
    onLostPointerCapture={() => setDragging(false)} onDoubleClick={() => pane.set(pane.limits.defaultSize)}
    onKeyDown={event => {
      const back = vertical ? 'ArrowLeft' : 'ArrowUp'
      const forward = vertical ? 'ArrowRight' : 'ArrowDown'
      switch (event.key) {
        case back: pane.set(pane.size - direction * 16); break
        case forward: pane.set(pane.size + direction * 16); break
        case 'Home': pane.set(pane.limits.defaultSize); break
        default: return
      }
      event.preventDefault()
    }} />
}
