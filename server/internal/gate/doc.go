// Package gate decides whether a pipeline may go on after a run. There are two
// questions: is anything wrong that nobody has accepted, and is anything wrong that was
// not, or clearly less so, in an earlier run?
package gate
