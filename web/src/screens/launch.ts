import { fillBlanks, repeatRun, startDemo, startRun } from '../api'
import { filled, missing, toSpec, type Plan } from '../plan'

/** The plan with the requests that were typed but not read yet: the click on the button came sooner. */
export const settled = async (p: Plan): Promise<Plan> => {
  const read = p.pasted?.trim() ? filled(p, await fillBlanks(p.graph, p.templates, p.pasted)) : p
  return { ...read, correcting: undefined }
}

/** Starts what is planned and returns the plan with the run it became. */
export const launch = async (p: Plan): Promise<Plan & { runId: string }> => ({ ...p, runId: await (p.held ? repeatRun(p.held) : startRun(toSpec(p))) })

/** The plan with the sample shop open. It closes with tmula, and opens at another address. */
export async function inShop(p: Plan): Promise<Plan> {
  const { baseUrl, curl } = await startDemo()
  const there = { ...p, target: baseUrl }
  return missing(p).length > 0 ? filled(there, await fillBlanks(p.graph, p.templates, curl)) : there
}
