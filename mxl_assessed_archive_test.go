package musicxml

import (
	"archive/zip"
	"bytes"
	"testing"

	"github.com/go-muse/musicxml/validation"
	"github.com/stretchr/testify/require"
)

const alternatePDF = "%PDF-1.4\n%%EOF\n"

func storedAlternateMXL() []byte {
	return structuralRolesArchive(`<container><rootfiles><rootfile full-path="score.musicxml"/><rootfile full-path="other.pdf" media-type="application/pdf"/></rootfiles></container>`,
		assessmentZIPFixture{name: "score.musicxml", body: structuralRolesScore("")},
		assessmentZIPFixture{name: "other.pdf", body: alternatePDF, method: zip.Store})
}

func TestDecodeMXLAdmittedDataOwnership(t *testing.T) {
	// Overwrite the actual borrowed buffer, including the stored entry.
	data := storedAlternateMXL()
	pkg, err := decodeAdmittedMXLPackage(t.Context(), data, defaultMXLLimits())
	require.NoError(t, err)
	clear(data)
	require.Len(t, pkg.RootFiles, 2)
	require.Equal(t, "score.musicxml", pkg.RootFiles[0].FullPath)
	require.Equal(t, "other.pdf", pkg.RootFiles[1].FullPath)
	require.Equal(t, "application/pdf", mediaTypeText(pkg.RootFiles[1].MediaType))
	require.Equal(t, []MXLResource{{Path: "other.pdf", Data: []byte(alternatePDF)}}, pkg.Resources)
}

func TestDecodeMXLAssessedArchiveAdmission(t *testing.T) {
	data := storedAlternateMXL()
	var account *validation.Account
	decodeMXLStageHook = func(stage string, a *validation.Account) {
		if stage == "conversion" {
			account = a
		}
	}
	t.Cleanup(func() { decodeMXLStageHook = nil })
	load := func(limit int64, lenient bool) (DecodeMXLResult, error) {
		account = nil
		result, err := DecodeMXLAssessed(t.Context(), bytes.NewReader(data), DecodeMXLAssessmentOptions{
			Assessment: MXLAssessmentOptions{MXL: MXLOptions{MaxArchiveBytes: limit}},
			Lenient:    lenient, SourceValues: true,
		})
		if account != nil {
			used, usageErr := account.Usage(validation.BudgetBufferedBytes)
			require.NoError(t, usageErr)
			require.Zero(t, used)
		}
		return result, err
	}

	size := int64(len(data))
	result, err := load(size-1, false)
	require.ErrorIs(t, err, ErrMXLTooLarge)
	require.Nil(t, result.Package)
	require.Nil(t, account)

	result, err = load(size, false)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.True(t, result.Accepted)
	require.NotNil(t, result.Package)
	require.NotNil(t, result.SourceValues)
	checkSourceValuesAgainstModel(t, result.SourceValues, result.Package.Document)

	// The source line leaves the alternate rendition opaque. Conversion
	// must still expand it, check its CRC and discard the partial package.
	offset := bytes.Index(data, []byte(alternatePDF))
	require.GreaterOrEqual(t, offset, 0)
	data[offset] ^= 1
	for _, lenient := range []bool{false, true} {
		result, err = load(size, lenient)
		require.ErrorIs(t, err, zip.ErrChecksum)
		require.ErrorIs(t, err, ErrInvalidMXL)
		require.NotNil(t, account)
		require.True(t, result.SourceLine.Satisfied())
		require.Equal(t, validation.ConversionFailed, result.Conversion.State)
		require.False(t, result.ModelLine.PackageReport().Requested)
		require.False(t, result.Accepted)
		require.Nil(t, result.Package)
		require.NotNil(t, result.SourceValues)
		require.False(t, result.SourceValues.Complete)
		require.NotEmpty(t, result.SourceValues.Values)
		for _, value := range result.SourceValues.Values {
			require.Nil(t, value.Owner)
		}
	}
}
