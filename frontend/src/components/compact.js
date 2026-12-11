// Shared sizing for compact controls (the dashboard toolbar and Settings).
// xedonium's buttons are px-3 py-2 with tracking-widest; these override that.

/** Compact button: 32 px tall, tighter padding and letter spacing. */
export const BTN = 'h-8 !px-2.5 !py-0 !gap-1.5 !tracking-wider'

/** Small button for actions inside a row (Undo, Reset, Rename…). */
export const BTN_SM = 'h-7 !px-2 !py-0 !gap-1 !tracking-wider'

/** Icon inside a compact button. */
export const ICON = 'h-3.5 w-3.5 shrink-0'

/** Text input matching BTN's height. xedonium focuses inputs with a 1 px
 *  border plus a 2 px ring, which reads as a 3 px frame at this size: drop the
 *  ring, so focus shows as the border turning bright (still 1 px). */
export const INPUT = '!h-8 !text-[13px] focus:!ring-0'

/** Card that wraps a borderless editor TextArea: the card's own 1 px border
 *  turns bright while the editor has focus (index.css removes the editor's ring). */
export const EDITOR_CARD = 'has-[textarea:focus]:!border-app-strong'

/** Vertical divider between toolbar groups (hidden on phones). */
export const SEP = 'mx-1 hidden !h-4 shrink-0 !self-center sm:block'
