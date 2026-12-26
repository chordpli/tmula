import { expect, it } from 'vitest'
import { addressOf, placeOf, type Place } from './place'

const places: Place[] = [
  { at: 'start' },
  { at: 'review' },
  { at: 'review', fix: 'address' },
  { at: 'runs' },
  { at: 'run', id: 'run-1' },
  { at: 'run', id: 'run-2', vs: 'run-1' },
  { at: 'shared', token: 'a+b/c=' },
]

it.each(places)('an address leads back to its place: %o', (place) => {
  expect(placeOf(new URL(addressOf(place), 'http://localhost').search)).toEqual(place)
})

it('leads to the start when it says nothing', () => {
  expect(placeOf('?utm_source=x')).toEqual({ at: 'start' })
})
