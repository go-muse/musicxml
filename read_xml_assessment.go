package musicxml

import (
	"context"
	"errors"

	"github.com/go-muse/musicxml/validation"
)

// xmlReadCheck owns one independent consumer. A source check can end while
// conversion is still reading. Model dictionaries are opened only if a
// candidate exists.
type xmlReadCheck struct {
	config       assessmentRunConfig
	dictionaries *DictionaryOptions
	report       validation.Report
	err          error
}

func prepareXMLCheck(opts assessmentOptions, target validation.Target) (xmlReadCheck, error) {
	var check xmlReadCheck
	if opts.Context&^validation.ContextFamilyAll != 0 {
		return check, &validation.ConfigurationError{Field: "Context", Reason: "unknown context families"}
	}
	def := profileSourceSemantics
	engine := sourceAssessmentEngineForProfile
	id := sourceDocumentID
	if target == validation.TargetModel {
		def = profileModelSemantics
		engine = modelAssessmentEngineForProfile
		id = modelDocumentID
	}
	normalized, dictionaries, load := opts.scenario(def)
	e, err := engine(normalized.Profile)
	if err != nil {
		return check, err
	}
	if load {
		if !dictionaryProfile(target, normalized.Profile) {
			return check, &validation.ConfigurationError{Field: "Dictionaries", Reason: "incompatible assessment profile"}
		}
		if err := validateDictionaryOptions(dictionaries); err != nil {
			return check, err
		}
		check.dictionaries = &dictionaries
	}
	a, err := validation.NewBudgetAccount(opts.Budgets)
	if err != nil {
		return check, err
	}
	check.config = assessmentRunConfig{Account: a, Engine: e, DocumentID: id, Profile: normalized.Profile, Context: opts.Context}
	return check, nil
}

func (c *xmlReadCheck) ready(ctx context.Context) bool {
	if c.dictionaries == nil {
		return true
	}
	c.config.Dictionaries, c.err = loadValidatedDictionarySet(ctx, c.config.Account, *c.dictionaries)
	if dictionaryImportTerminal(c.err) || c.config.Dictionaries == nil {
		if c.err == nil {
			c.err = &validation.IncompleteError{Reason: "missing-dictionaries"}
		}
		c.close()
		return false
	}
	return true
}

func (c *xmlReadCheck) close() {
	if set := c.config.Dictionaries; set != nil {
		c.err = errors.Join(c.err, set.Close())
		c.config.Dictionaries = nil
	}
}

func (c *xmlReadCheck) attach(s *observingXMLSource) {
	if !c.ready(s.ctx) {
		return
	}
	cfg := c.config
	session, err := cfg.begin(s.ctx)
	if err != nil {
		c.err = errors.Join(c.err, err)
		c.close()
		return
	}
	run := &sourceAssessmentRun{ctx: s.ctx, source: s, session: session, documentID: cfg.DocumentID, account: cfg.Account}
	s.detach = func(cause error) {
		report, finishErr := run.finish(cause)
		c.report = report
		c.err = errors.Join(c.err, cause, finishErr)
		c.close()
		s.observer = nil
		s.detach = nil
	}
	if err := run.attachObserver(cfg, observationForProfile(cfg)); err != nil {
		s.detach(err)
		return
	}
	s.observer.borrowedScanner = s.lexical
}

func (c *xmlReadCheck) assess(ctx context.Context, doc Document) {
	if !c.ready(ctx) {
		return
	}
	report, _, err := assessModelWithConfig(ctx, doc, c.config, modelWalkOptions{})
	c.report = report
	c.err = errors.Join(c.err, err)
	c.close()
}
