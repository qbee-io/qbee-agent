// Copyright 2023 qbee.io
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// SPDX-License-Identifier: Apache-2.0

package configuration_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"go.qbee.io/agent/app/agent"
	"go.qbee.io/agent/app/configuration"
	"go.qbee.io/agent/app/utils/assert"
	"go.qbee.io/agent/app/utils/runner"
)

func Test_FileDistributionBundle(t *testing.T) {
	r := runner.New(t)

	localFileRef := "file:///apt-repo/repo/qbee-test_2.1.1_all.deb"

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{Files: []configuration.File{{Source: localFileRef, Destination: r.GetStateDirectory() + "/test1"}}},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	expectedReports := []string{
		fmt.Sprintf("[INFO] Successfully downloaded file %[1]s to %s/test1",
			localFileRef, r.GetStateDirectory()),
	}
	assert.Equal(t, reports, expectedReports)

	output := r.MustExec("md5sum", r.GetStateDirectory()+"/test1")
	assert.Equal(t, string(output), "e45340c618b94c459663efc454ea1a50  "+r.GetStateDirectory()+"/test1")
}

func Test_FileDistributionBundle_IsTemplate(t *testing.T) {
	r := runner.New(t)

	fileManagerPath := "/src.txt"
	r.CreateFileWithPerms(fileManagerPath, []byte("example: {{test-key}}, {{unknown-key}}, {{broken-tag"), 0644)
	localFileRef := "file://" + fileManagerPath
	destFile := r.GetStateDirectory() + "/test1"

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destFile, IsTemplate: true},
						},
						TemplateParameters: []configuration.TemplateParameter{
							{Key: "test-key", Value: "test-value"},
						},
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	expectedReports := []string{
		fmt.Sprintf("[INFO] Successfully rendered template file %[1]s to %s", localFileRef, destFile),
	}
	assert.Equal(t, reports, expectedReports)

	output := r.MustExec("cat", destFile)
	assert.Equal(t, string(output), "example: test-value, {{unknown-key}}, {{broken-tag")
}

func Test_FileDistributionBundle_TemplateUsingParameters(t *testing.T) {
	r := runner.New(t)

	fileManagerPath := "/src.txt"
	r.CreateFileWithPerms(fileManagerPath, []byte("example: {{test-param}}, {{test-secret}}"), 0644)
	localFileRef := "file://" + fileManagerPath
	destFile := r.GetStateDirectory() + "/test1"

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution, configuration.BundleParameters},
		BundleData: configuration.BundleData{
			Parameters: &configuration.ParametersBundle{
				Metadata: configuration.Metadata{Enabled: true},
				Parameters: []configuration.Parameter{
					{Key: "param1", Value: "plain-text-value"},
				},
				Secrets: []configuration.Parameter{
					{Key: "secret1", Value: "secret-value"},
				},
			},
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destFile, IsTemplate: true},
						},
						TemplateParameters: []configuration.TemplateParameter{
							{Key: "test-param", Value: "$(param1)"},
							{Key: "test-secret", Value: "$(secret1)"},
						},
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	expectedReports := []string{
		fmt.Sprintf("[INFO] Successfully rendered template file %[1]s to %s", localFileRef, destFile),
	}
	assert.Equal(t, reports, expectedReports)

	output := r.MustExec("cat", destFile)
	assert.Equal(t, string(output), "example: plain-text-value, secret-value")
}

func Test_FileDistributionBundle_AfterCommand(t *testing.T) {
	r := runner.New(t)

	localFileRef := "file:///apt-repo/repo/qbee-test_2.1.1_all.deb"
	destFile := r.GetStateDirectory() + "/test1"

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destFile},
						},
						AfterCommand: "echo 'it worked!' > " + r.GetStateDirectory() + "/test2",
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	// execute configuration bundles
	expectedReports := []string{
		fmt.Sprintf("[INFO] Successfully downloaded file %[1]s to %s", localFileRef, destFile),
		"[INFO] Successfully executed after command",
	}
	assert.Equal(t, reports, expectedReports)

	// check if package was correctly installed
	output := r.MustExec("md5sum", destFile)
	assert.Equal(t, string(output), "e45340c618b94c459663efc454ea1a50  "+destFile)

	output = r.MustExec("cat", r.GetStateDirectory()+"/test2")
	assert.Equal(t, string(output), "it worked!")
}

// An after command which did not complete is retried on the next agent run, even though the file is in place.
func Test_FileDistributionBundle_AfterCommand_RetriedOnNextRun(t *testing.T) {
	r := runner.New(t)

	localFileRef := "file:///apt-repo/repo/qbee-test_2.1.1_all.deb"
	destFile := r.GetStateDirectory() + "/test1"
	flagFile := r.GetStateDirectory() + "/flag"
	resultFile := r.GetStateDirectory() + "/result"

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destFile},
						},
						// the after command is killed, as by a power failure, until the flag file exists
						AfterCommand: "test -f " + flagFile + " || kill -9 $$; echo -n done > " + resultFile,
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	expectedReports := []string{
		fmt.Sprintf("[INFO] Successfully downloaded file %[1]s to %s", localFileRef, destFile),
		"[ERR] After command failed: signal: killed",
	}
	assert.Equal(t, reports, expectedReports)

	r.MustExec("touch", flagFile)

	reports, _ = configuration.ExecuteTestConfigInDocker(r, agentConfig)
	assert.Equal(t, reports, []string{"[INFO] Successfully executed after command"})

	output := r.MustExec("cat", resultFile)
	assert.Equal(t, string(output), "done")

	// once the after command ran to its end, it is not run again for unchanged files
	reports, _ = configuration.ExecuteTestConfigInDocker(r, agentConfig)
	assert.Equal(t, len(reports), 0)
}

func Test_FileDistributionBundle_PreCondition_True(t *testing.T) {
	r := runner.New(t)

	localFileRef := "file:///apt-repo/repo/qbee-test_2.1.1_all.deb"
	destFile := r.GetStateDirectory() + "/test1"
	// commit config for the device
	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destFile},
						},
						PreCondition: "true",
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	// execute configuration bundles
	expectedReports := []string{
		fmt.Sprintf("[INFO] Successfully downloaded file %[1]s to %s",
			localFileRef, destFile),
	}
	assert.Equal(t, reports, expectedReports)

	// check if package was correctly installed
	output := r.MustExec("md5sum", destFile)
	assert.Equal(t, string(output), "e45340c618b94c459663efc454ea1a50  "+destFile)
}

func Test_FileDistributionBundle_PreCondition_False(t *testing.T) {
	r := runner.New(t)

	localFileRef := "file:///apt-repo/repo/qbee-test_2.1.1_all.deb"

	// commit config for the device
	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: "/tmp/test1"},
						},
						PreCondition: "false",
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	assert.Empty(t, reports)

	// check if file was created
	output := r.MustExec("ls", "/tmp/")
	assert.Equal(t, string(output), "")
}

func Test_FileDistributionBundle_Destination_Dirname_Exists(t *testing.T) {
	r := runner.New(t)

	destDir := r.GetStateDirectory()
	filename := "qbee-test_2.1.1_all.deb"
	localFileRef := "file:///apt-repo/repo/" + filename

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destDir},
						},
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	expectedReports := []string{
		fmt.Sprintf(
			"[INFO] Successfully downloaded file %[1]s to %s",
			localFileRef,
			filepath.Join(destDir, filename),
		),
	}
	assert.Equal(t, reports, expectedReports)

	output := r.MustExec("md5sum", filepath.Join(destDir, filename))
	assert.Equal(t, string(output), fmt.Sprintf("e45340c618b94c459663efc454ea1a50  %s", filepath.Join(destDir, filename)))
}

func Test_FileDistributionBundle_Destination_Regular_Path(t *testing.T) {
	r := runner.New(t)

	localFileRef := "file:///apt-repo/repo/qbee-test_2.1.1_all.deb"
	destFile := r.GetStateDirectory() + "/qbee-test_2.1.1_all.deb"

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destFile},
						},
						PreCondition: "true",
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	expectedReports := []string{
		fmt.Sprintf(
			"[INFO] Successfully downloaded file %[1]s to %s",
			localFileRef,
			destFile,
		),
	}
	assert.Equal(t, reports, expectedReports)

	// check if package was correctly installed
	output := r.MustExec("md5sum", destFile)
	assert.Equal(t, string(output), fmt.Sprintf("e45340c618b94c459663efc454ea1a50  %s", destFile))
}

func Test_FileDistributionBundle_Destination_Dirname_NotExists(t *testing.T) {
	r := runner.New(t)

	localFileRef := "file:///apt-repo/repo/qbee-test_2.1.1_all.deb"
	destDir := "/tmp/doesnotexist/"

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destDir},
						},
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	assert.Empty(t, reports)

	output := r.MustExec("ls", "/tmp/")
	assert.Equal(t, string(output), "")
}

func Test_FileDistributionBundle_Destination_Is_Empty(t *testing.T) {
	r := runner.New(t)

	localFileRef := "file:///apt-repo/repo/qbee-test_2.1.1_all.deb"
	destDir := ""

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destDir},
						},
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	assert.Empty(t, reports)
}

func Test_FileDistirbution_No_Reports_Connectivity_Issues(t *testing.T) {
	r := runner.New(t)

	r.CreateJSON("/etc/qbee/qbee-agent.json", agent.Config{
		DeviceHubServer: "some-non-existing-host",
		DeviceHubPort:   "8888",
	})

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: "/non-existing-file", Destination: "/tmp/test1"},
						},
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	assert.Empty(t, reports)
}

func Test_ResumeDownload(t *testing.T) {
	r := runner.New(t)

	// make sure we use a directory path that exists inside the container
	sourcePath := "/var/lib/test.txt"
	if r.GetUnprivileged() {
		// this effectively maps to the unprivileged user's home directory
		sourcePath = filepath.Dir(r.GetStateDirectory()) + "/test.txt"
	}

	destinationPath := fmt.Sprintf("%s.downloaded", sourcePath)
	partialContents := "this is the cont"
	fileContents := partialContents + "ents of the file"

	r.CreateFileWithPerms(sourcePath, []byte(fileContents), 0644)

	originalHash := strings.Fields(string(r.MustExec("sha256sum", sourcePath)))[0]

	partialFilePath := configuration.GetPartialDownloadFilePath(destinationPath, originalHash)

	// a leftover partial download of the same destination, but of different contents
	stalePartialFilePath := configuration.GetPartialDownloadFilePath(destinationPath, strings.Repeat("a", 64))
	partialDirectoryPath := filepath.Dir(partialFilePath)

	localFileRef := "file://" + sourcePath
	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{Files: []configuration.File{{Source: localFileRef, Destination: destinationPath}}},
				},
			},
		},
	}

	tests := []struct {
		name             string
		existingContents string
		expectSuccess    bool
	}{
		{"empty partial file", "", true},
		{"valid partial file", partialContents, true},
		{"corrupted partial file", partialContents + " this breaks it", false},
		{"full file as partial file", fileContents, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Remove any file from previous tests
			r.MustExec("rm", "-f", destinationPath)
			r.MustExec("rm", "-f", partialFilePath)
			r.MustExec("rm", "-f", stalePartialFilePath)
			r.MustExec("mkdir", "-p", partialDirectoryPath)
			r.MustExec("chmod", "0700", partialDirectoryPath)

			// write partial file to cache, all users should be able to delete/read it
			r.CreateFile(partialFilePath, []byte(tt.existingContents))
			r.CreateFile(stalePartialFilePath, []byte("leftover from another revision"))

			// make sure the unprivileged user can read the file if needed
			if r.GetUnprivileged() {
				r.MustExec("chown", runner.UnprivilegedUser+":"+runner.UnprivilegedUser, partialDirectoryPath)
				r.MustExec("chown", runner.UnprivilegedUser+":"+runner.UnprivilegedUser, partialFilePath)
				r.MustExec("chown", runner.UnprivilegedUser+":"+runner.UnprivilegedUser, stalePartialFilePath)
			}

			output := r.MustExec("cat", partialFilePath)
			assert.Equal(t, string(output), tt.existingContents)

			reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

			// partial downloads for other digests must always be cleaned up
			_, err := r.Exec("test", "-e", stalePartialFilePath)
			assert.NotEqual(t, err, nil)
			_, err = r.Exec("test", "-e", partialDirectoryPath)
			assert.NotEqual(t, err, nil)

			if tt.expectSuccess {
				output := r.MustExec("sha256sum", destinationPath)
				assert.Equal(t, string(output), fmt.Sprintf("%s  %s", originalHash, destinationPath))

				expectedReports := []string{
					fmt.Sprintf("[INFO] Successfully downloaded file %[1]s to %s", localFileRef, destinationPath),
				}
				assert.Equal(t, reports, expectedReports)

			} else {
				expectedReports := []string{
					fmt.Sprintf("[ERR] Unable to download file %[1]s to %s", localFileRef, destinationPath),
				}
				assert.Equal(t, reports, expectedReports)
			}
		})
	}
}

func Test_FileDistributionBundle_NoSpace(t *testing.T) {
	r := runner.New(t)

	sourcePath := "/var/lib/test.txt"
	destinationPath := "/proc/test.txt"
	fileContents := "this is the contents of the file"
	r.CreateFile(sourcePath, []byte(fileContents))

	localFileRef := "file://" + sourcePath

	agentConfig := configuration.CommittedConfig{
		Bundles: []string{configuration.BundleFileDistribution},
		BundleData: configuration.BundleData{
			FileDistribution: &configuration.FileDistributionBundle{
				Metadata: configuration.Metadata{Enabled: true},
				FileSets: []configuration.FileSet{
					{
						Files: []configuration.File{
							{Source: localFileRef, Destination: destinationPath},
						},
					},
				},
			},
		},
	}

	reports, _ := configuration.ExecuteTestConfigInDocker(r, agentConfig)

	assert.Equal(t, reports, []string{
		fmt.Sprintf("[ERR] Unable to download file %s to %s", localFileRef, destinationPath),
	})
}
