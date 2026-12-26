import { expect, it } from 'vitest'
import { millis, percent, rate, sentence, times } from './format'

it('never rounds a failure away, nor the few that did not fail', () => {
  expect([0, 0.0001, 0.0049, 0.02, 0.5, 0.994, 0.996, 0.9999, 1].map(percent)).toEqual(['0%', '<0.1%', '0.5%', '2%', '50%', '99%', '>99%', '>99%', '100%'])
})

it('writes numbers as the engine does', () => {
  expect([0.25, 9.96, 39.4, 1432.6].map(rate)).toEqual(['0.3', '10', '39', '1,433'])
  expect([millis(0.2, 'en'), millis(12.4, 'en'), millis(1500, 'en'), millis(2000, 'ko')]).toEqual(['1 ms', '12 ms', '1.5 s', '2초'])
  expect([times(3, 'en'), times(2.5, 'ko')]).toEqual(['3×', '2.5배'])
})

it('makes a sentence of what the engine says', () => {
  expect(sentence('the file is empty')).toBe('The file is empty.')
  expect(sentence('빈 파일이에요')).toBe('빈 파일이에요.')
  expect(['Done.', 'Is it?', 'It said “no.”'].map(sentence)).toEqual(['Done.', 'Is it?', 'It said “no.”'])
})
