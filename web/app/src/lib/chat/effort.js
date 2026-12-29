// Pi's effort levels, weakest first.
const LEVELS = ['off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']

export const effortLabel = level => level === 'xhigh' ? 'Extra high' : level.charAt(0).toUpperCase() + level.slice(1)

// fitEffort keeps a level the model has. Otherwise it takes the next stronger
// one, else the strongest it has. "Off" often only means that the last model
// had no levels, so it becomes medium rather than the weakest.
export function fitEffort(level, levels) {
  if (!levels?.length || levels.includes(level)) return level
  if (level === 'off' && levels.includes('medium')) return 'medium'
  const at = LEVELS.indexOf(level)
  return levels.find(l => LEVELS.indexOf(l) > at) || levels.at(-1)
}
