/**
 * Copyright 2026 uk
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package job

import (
	"fmt"
	"goto/pkg/server/middleware"
	"goto/pkg/util"
	payloadutil "goto/pkg/util/payload"
	"net/http"
	"os"
	"strings"

	"github.com/gorilla/mux"
)

var (
	Middleware = middleware.NewMiddleware("jobs", setRoutes, nil)
)

// setRoutes registers the /jobs API routes for adding, running, stopping, removing and reporting jobs, scripts and results.
func setRoutes(r *mux.Router) {
	jobsRouter := middleware.RootPath("/jobs")
	util.AddRoute(jobsRouter, "/add", addOrUpdateJob, "POST", "PUT")
	util.AddRoute(jobsRouter, "/update", addOrUpdateJob, "POST", "PUT")
	util.AddRoute(jobsRouter, "/add/script/{name}", storeJobScriptOrFile, "POST", "PUT")
	util.AddRouteQO(jobsRouter, "/store/file/{name}", storeJobScriptOrFile, "path", "POST", "PUT")
	util.AddRoute(jobsRouter, "/{jobs}/remove", removeJob, "POST")
	util.AddRoute(jobsRouter, "/clear", clearJobs, "POST")
	util.AddRoute(jobsRouter, "/run/all", runJobs, "POST")
	util.AddRoute(jobsRouter, "/run/{jobs}", runJobs, "POST")
	util.AddRoute(jobsRouter, "/{jobs}/run", runJobs, "POST")
	util.AddRoute(jobsRouter, "/{jobs}/stop", stopJobs, "POST")
	util.AddRoute(jobsRouter, "/stop/all", stopJobs, "POST")
	util.AddRoute(jobsRouter, "/{job}/results", getJobResults, "GET")
	util.AddRoute(jobsRouter, "/results", getJobResults, "GET")
	util.AddRoute(jobsRouter, "/results/clear", clearJobResults, "POST")
	util.AddRoute(jobsRouter, "/scripts", getScripts, "GET")
	util.AddRoute(jobsRouter, "", getJobs, "GET")
}

// addOrUpdateJob parses a job from the request body and adds it to the manager, replacing any existing job of that name.
func addOrUpdateJob(w http.ResponseWriter, r *http.Request) {
	msg := ""
	if job, err := ParseJob(r); err == nil {
		if existing, err := Manager.AddJob(job); err != nil {
			msg = fmt.Sprintf("Failed to add/update job: %s", util.ToJSONText(job))
		} else if existing {
			msg = fmt.Sprintf("Updated Job: %s", util.ToJSONText(job))
		} else {
			msg = fmt.Sprintf("Added Job: %s", util.ToJSONText(job))
		}
	} else {
		w.WriteHeader(http.StatusBadRequest)
		msg = fmt.Sprintf("Failed to add job with error: %s", err.Error())
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// storeJobScriptOrFile stores the request body as a job script (creating a job for it) or as a plain file at the given path.
func storeJobScriptOrFile(w http.ResponseWriter, r *http.Request) {
	msg := ""
	name := util.GetStringParamValue(r, "name")
	path := util.GetStringParamValue(r, "path")
	content := util.ReadBytes(r.Body)
	script := strings.Contains(r.RequestURI, "script")

	if script || path == "" {
		path, _ = os.Getwd()
	}
	exists := Manager.getScripts()[name] != nil
	if scriptName, path, ok := Manager.StoreJobScriptOrFile(path, name, content, script); ok {
		existingOrNew := "Stored New"
		if exists {
			existingOrNew = "Replaced Existing"
		}
		if script {
			msg = fmt.Sprintf("%s Job Script [%s] at path [%s], and Job created with name [%s]", existingOrNew, scriptName, path, scriptName)
		} else {
			msg = fmt.Sprintf("%s File [%s] at path [%s]", existingOrNew, name, path)
		}
	} else {
		msg = fmt.Sprintf("Failed to store Job file [%s] at path [%s]", name, path)
		w.WriteHeader(http.StatusBadRequest)
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// removeJob removes the named jobs and their runs from the manager.
func removeJob(w http.ResponseWriter, r *http.Request) {
	msg := ""
	if jobs, present := util.GetListParam(r, "jobs"); present {
		Manager.removeJobs(jobs)
		msg = fmt.Sprintf("Jobs Removed: %s", jobs)
	} else {
		w.WriteHeader(http.StatusNotAcceptable)
		msg = "No jobs"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// getJobs reports all the jobs as JSON.
func getJobs(w http.ResponseWriter, r *http.Request) {
	util.AddLogMessage("Reporting jobs", r)
	payloadutil.WriteJsonPayload(w, Manager.getJobs())
}

// getScripts reports all the stored job scripts as JSON.
func getScripts(w http.ResponseWriter, r *http.Request) {
	util.AddLogMessage("Reporting job scripts ", r)
	payloadutil.WriteJsonPayload(w, Manager.getScripts())
}

// runJobs starts the named jobs, or all jobs when none are named.
func runJobs(w http.ResponseWriter, r *http.Request) {
	msg := ""
	names, _ := util.GetListParam(r, "jobs")
	jobNames, jobsToRun := Manager.getJobsToRun(names)
	if len(jobsToRun) > 0 {
		Manager.runJobs(jobsToRun)
		msg = fmt.Sprintf("Jobs %+v started", jobNames)
	} else {
		w.WriteHeader(http.StatusNotAcceptable)
		msg = "No jobs to run"
	}
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// stopJobs stops the named jobs, or all jobs when none are named.
func stopJobs(w http.ResponseWriter, r *http.Request) {
	jobs, present := util.GetListParam(r, "jobs")
	Manager.lock.RLock()
	if !present {
		for j := range Manager.jobs {
			jobs = append(jobs, j)
		}
	}
	Manager.lock.RUnlock()
	Manager.stopJobs(jobs)
	msg := fmt.Sprintf("Jobs %+v stopped", jobs)
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// clearJobs resets the job manager, dropping all jobs, runs, scripts and watchers.
func clearJobs(w http.ResponseWriter, r *http.Request) {
	Manager.init()
	msg := "Jobs Cleared"
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// clearJobResults discards the recorded runs, and so the results, of all jobs.
func clearJobResults(w http.ResponseWriter, r *http.Request) {
	msg := "Job Results Cleared"
	Manager.lock.Lock()
	Manager.jobRuns = map[string]map[int]*JobRunContext{}
	Manager.lock.Unlock()
	fmt.Fprintln(w, msg)
	util.AddLogMessage(msg, r)
}

// getJobResults reports the results of the named job, or of all jobs when none is named.
func getJobResults(w http.ResponseWriter, r *http.Request) {
	msg := ""
	if job, present := util.GetStringParam(r, "job"); present {
		msg = fmt.Sprintf("Results reported for job: %s", job)
		payloadutil.WriteJsonPayload(w, Manager.getJobResults(job))
	} else {
		msg = "Results reported for all jobs"
		payloadutil.WriteJsonPayload(w, Manager.getAllJobsResults())
	}
	util.AddLogMessage(msg, r)
}

// ParseJob parses and validates a job from the request body.
func ParseJob(r *http.Request) (*Job, error) {
	return ParseJobFromPayload(util.Read(r.Body))
}
