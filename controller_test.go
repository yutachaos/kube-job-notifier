package main

import (
	"errors"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	core "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/cache"
)

func TestJobFinishedTransition(t *testing.T) {
	cond := func(types ...batchv1.JobConditionType) *batchv1.Job {
		job := &batchv1.Job{}
		for _, ct := range types {
			job.Status.Conditions = append(job.Status.Conditions, batchv1.JobCondition{Type: ct, Status: v1.ConditionTrue})
		}
		return job
	}

	tests := []struct {
		name          string
		oldJob        *batchv1.Job
		newJob        *batchv1.Job
		wantSucceeded bool
		wantFailed    bool
	}{
		{"still running", cond(), cond(), false, false},
		{"pod failed but job retries", &batchv1.Job{}, &batchv1.Job{Status: batchv1.JobStatus{Failed: 1}}, false, false},
		{"one of several completions succeeded", &batchv1.Job{}, &batchv1.Job{Status: batchv1.JobStatus{Succeeded: 1}}, false, false},
		{"job completed", cond(), cond(batchv1.JobComplete), true, false},
		{"job completed after success criteria met", cond(batchv1.JobSuccessCriteriaMet), cond(batchv1.JobSuccessCriteriaMet, batchv1.JobComplete), true, false},
		{"job failed after exhausting retries", cond(), cond(batchv1.JobFailed), false, true},
		{"job failed after failure target", cond(batchv1.JobFailureTarget), cond(batchv1.JobFailureTarget, batchv1.JobFailed), false, true},
		{"already completed", cond(batchv1.JobComplete), cond(batchv1.JobComplete), false, false},
		{"already failed", cond(batchv1.JobFailed), cond(batchv1.JobFailed), false, false},
		{
			"condition present but not true",
			cond(),
			&batchv1.Job{Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: v1.ConditionFalse}}}},
			false, false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotSucceeded, gotFailed := jobFinishedTransition(tt.oldJob, tt.newJob)
			if gotSucceeded != tt.wantSucceeded || gotFailed != tt.wantFailed {
				t.Errorf("got (succeeded=%t, failed=%t), want (succeeded=%t, failed=%t)",
					gotSucceeded, gotFailed, tt.wantSucceeded, tt.wantFailed)
			}
		})
	}
}

func TestGetLogMode(t *testing.T) {
	tests := []struct {
		name        string
		annotations map[string]string
		annotation  string
		expected    logMode
	}{
		{
			name: "owner container",
			annotations: map[string]string{
				"foo": "bar",
			},
			annotation: "",
			expected:   ownerContainer,
		},
		{
			name: "owner container",
			annotations: map[string]string{
				"foo":                     "bar",
				"logging.k8s.io/log-mode": "OwnerContainer",
			},
			annotation: "logging.k8s.io/log-mode",
			expected:   ownerContainer,
		},
		{
			name: "pod only",
			annotations: map[string]string{
				"foo":                     "bar",
				"logging.k8s.io/log-mode": "PodOnly",
			},
			annotation: "logging.k8s.io/log-mode",
			expected:   podOnly,
		},
		{
			name: "pod containers",
			annotations: map[string]string{
				"foo":                     "bar",
				"logging.k8s.io/log-mode": "PodContainers",
			},
			annotation: "logging.k8s.io/log-mode",
			expected:   podContainers,
		},
		{
			name: "invalid",
			annotations: map[string]string{
				"foo":                     "bar",
				"logging.k8s.io/log-mode": "invalid",
			},
			annotation: "logging.k8s.io/log-mode",
			expected:   ownerContainer,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual := getLogMode(test.annotations, test.annotation)
			if actual != test.expected {
				t.Errorf("expected log mode %d, but got %d", test.expected, actual)
			}
		})
	}
}

func TestGetJobLogs(t *testing.T) {
	type args struct {
		clientset   kubernetes.Interface
		pod         corev1.Pod
		cronJobName string
		mode        logMode
	}
	tests := []struct {
		name string
		args args
		want string
	}{
		{
			name: "get logs from pod with one container",
			args: args{
				clientset: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-pod",
						Namespace: "test-ns",
					},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{Name: "test-container"},
						},
					},
				}),
				pod: corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-pod",
						Namespace: "test-ns",
					},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{Name: "test-container"},
						},
					},
				},
				cronJobName: "",
				mode:        podContainers,
			},
			want: "fake logs",
		},
		{
			name: "get logs from pod with multiple containers",
			args: args{
				clientset: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-pod",
						Namespace: "test-ns",
					},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{Name: "test-container1"},
							{Name: "test-container2"},
						},
					},
				}),
				pod: corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-pod",
						Namespace: "test-ns",
					},
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{
							{Name: "test-container1"},
							{Name: "test-container2"},
						},
					}},
				cronJobName: "",
				mode:        podContainers,
			},
			want: "Container test-container1 logs:\r\nfake logs\r\nContainer test-container2 logs:\r\nfake logs\r\n",
		},
		{
			name: "get logs from pod only",
			args: args{
				clientset: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "test-pod",
						Namespace: "test-ns",
					},
				}),
				pod:         corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "test-ns"}},
				cronJobName: "",
				mode:        podOnly,
			},
			want: "fake logs",
		},
		{
			name: "get logs from cron job",
			args: args{
				clientset:   fake.NewSimpleClientset(),
				pod:         corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "test-ns"}},
				cronJobName: "test-cronjob",
				mode:        ownerContainer,
			},
			want: "fake logs",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {

			if got := getJobLogs(tt.args.clientset, tt.args.pod, tt.args.cronJobName, tt.args.mode); got != tt.want {
				t.Errorf("getJobLogs() = %v, want %v", got, tt.want)
			}
		})
	}
}
func addListPodsReactor(fakeClient *fake.Clientset, obj runtime.Object) *fake.Clientset {
	fakeClient.AddReactor("list", "pods", func(action core.Action) (handled bool, ret runtime.Object, err error) {
		return true, obj, nil
	})
	return fakeClient
}

func TestGetPodFromControllerUID(t *testing.T) {
	backoffLimit := int32(0)
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default", UID: "test-uid"},
		Spec:       batchv1.JobSpec{BackoffLimit: &backoffLimit},
	}

	t.Run("returns last pod when pods exist", func(t *testing.T) {
		pods := &v1.PodList{
			Items: []v1.Pod{
				{ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Labels: map[string]string{searchLabel: "test-uid"}}},
				{ObjectMeta: metav1.ObjectMeta{Name: "pod-2", Labels: map[string]string{searchLabel: "test-uid"}}},
			},
		}
		fakeClient := addListPodsReactor(&fake.Clientset{}, pods)
		got, err := getPodFromControllerUID(fakeClient, job)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Name != "pod-2" {
			t.Errorf("expected pod-2, got %s", got.Name)
		}
	})

	t.Run("returns error when pod list is empty", func(t *testing.T) {
		pods := &v1.PodList{Items: []v1.Pod{}}
		fakeClient := addListPodsReactor(&fake.Clientset{}, pods)
		_, err := getPodFromControllerUID(fakeClient, job)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("returns error on API failure", func(t *testing.T) {
		fakeClient := &fake.Clientset{}
		fakeClient.AddReactor("list", "pods", func(action core.Action) (handled bool, ret runtime.Object, err error) {
			return true, nil, errors.New("api error")
		})
		_, err := getPodFromControllerUID(fakeClient, job)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	t.Run("returns most recently created pod regardless of name order", func(t *testing.T) {
		base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		pods := &v1.PodList{
			Items: []v1.Pod{
				{ObjectMeta: metav1.ObjectMeta{Name: "test-job-abcde", Labels: map[string]string{searchLabel: "test-uid"}, CreationTimestamp: metav1.NewTime(base.Add(2 * time.Minute))}},
				{ObjectMeta: metav1.ObjectMeta{Name: "test-job-fghij", Labels: map[string]string{searchLabel: "test-uid"}, CreationTimestamp: metav1.NewTime(base)}},
				{ObjectMeta: metav1.ObjectMeta{Name: "test-job-klmno", Labels: map[string]string{searchLabel: "test-uid"}, CreationTimestamp: metav1.NewTime(base.Add(time.Minute))}},
			},
		}
		fakeClient := addListPodsReactor(&fake.Clientset{}, pods)
		got, err := getPodFromControllerUID(fakeClient, job)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Name != "test-job-abcde" {
			t.Errorf("expected test-job-abcde, got %s", got.Name)
		}
	})

	t.Run("lists pods without a limit", func(t *testing.T) {
		var gotLimit int64 = -1
		fakeClient := &fake.Clientset{}
		fakeClient.AddReactor("list", "pods", func(action core.Action) (handled bool, ret runtime.Object, err error) {
			gotLimit = action.(core.ListActionImpl).ListOptions.Limit
			return true, &v1.PodList{Items: []v1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "pod-1", Labels: map[string]string{searchLabel: "test-uid"}}}}}, nil
		})

		if _, err := getPodFromControllerUID(fakeClient, job); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotLimit != 0 {
			t.Errorf("expected no list limit, got %d", gotLimit)
		}
	})
}

func TestGetCronJobNameFromOwnerReferences(t *testing.T) {
	tests := []struct {
		name   string
		owners []metav1.OwnerReference
		want   string
	}{
		{"no owner references", nil, ""},
		{"owned by CronJob", []metav1.OwnerReference{{Kind: "CronJob", Name: "my-cronjob", APIVersion: "batch/v1"}}, "my-cronjob"},
		{"owned by something else", []metav1.OwnerReference{{Kind: "Workflow", Name: "my-workflow"}}, ""},
		{
			"CronJob among several owners",
			[]metav1.OwnerReference{{Kind: "Workflow", Name: "my-workflow"}, {Kind: "CronJob", Name: "my-cronjob"}},
			"my-cronjob",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "test-job", OwnerReferences: tt.owners}}
			if got := getCronJobNameFromOwnerReferences(job); got != tt.want {
				t.Errorf("expected %q, got %q", tt.want, got)
			}
		})
	}
}

func TestWaitForPodRunning(t *testing.T) {
	t.Run("returns nil when pod is already Running", func(t *testing.T) {
		pod := corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodRunning},
		}
		fakeClient := fake.NewSimpleClientset(&pod)
		err := waitForPodRunning(fakeClient, pod)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("returns nil when pod is Succeeded", func(t *testing.T) {
		pod := corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodSucceeded},
		}
		fakeClient := fake.NewSimpleClientset(&pod)
		err := waitForPodRunning(fakeClient, pod)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("returns nil when pod is Failed", func(t *testing.T) {
		pod := corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
			Status:     corev1.PodStatus{Phase: corev1.PodFailed},
		}
		fakeClient := fake.NewSimpleClientset(&pod)
		err := waitForPodRunning(fakeClient, pod)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("returns error when pod get fails", func(t *testing.T) {
		pod := corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
		}
		fakeClient := &fake.Clientset{}
		fakeClient.AddReactor("get", "pods", func(action core.Action) (handled bool, ret runtime.Object, err error) {
			return true, nil, errors.New("api error")
		})
		err := waitForPodRunning(fakeClient, pod)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

func TestAsyncHandlerDoesNotBlock(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	deleted := false
	h := asyncHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { <-release },
		UpdateFunc: func(oldObj, newObj any) { <-release },
		DeleteFunc: func(obj any) { deleted = true },
	})

	done := make(chan struct{})
	go func() {
		h.OnAdd(&batchv1.Job{}, false)
		h.OnUpdate(&batchv1.Job{}, &batchv1.Job{})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler blocked on a slow add/update")
	}

	h.OnDelete(&batchv1.Job{})
	if !deleted {
		t.Error("expected delete handler to run synchronously")
	}
}

func TestDeletedJobFromObj(t *testing.T) {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "test-job"}}

	tests := []struct {
		name   string
		obj    any
		wantOK bool
	}{
		{"job", job, true},
		{"tombstone with job", cache.DeletedFinalStateUnknown{Key: "default/test-job", Obj: job}, true},
		{"tombstone with unexpected object", cache.DeletedFinalStateUnknown{Key: "default/test-pod", Obj: &v1.Pod{}}, false},
		{"unexpected object", &v1.Pod{}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := deletedJobFromObj(tt.obj)
			if ok != tt.wantOK {
				t.Fatalf("expected ok=%t, got %t", tt.wantOK, ok)
			}
			if ok && got.Name != "test-job" {
				t.Errorf("expected test-job, got %s", got.Name)
			}
		})
	}
}

func TestWaitForJobPod(t *testing.T) {
	orig := jobPodLookupBackoff
	jobPodLookupBackoff = wait.Backoff{Duration: time.Millisecond, Factor: 1, Steps: 3}
	defer func() { jobPodLookupBackoff = orig }()

	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default", UID: "test-uid"}}
	pod := v1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "test-job-abcde", Labels: map[string]string{searchLabel: "test-uid"}}}

	newClient := func(emptyLists int) (*fake.Clientset, *int) {
		calls := 0
		fakeClient := &fake.Clientset{}
		fakeClient.AddReactor("list", "pods", func(action core.Action) (handled bool, ret runtime.Object, err error) {
			calls++
			if calls <= emptyLists {
				return true, &v1.PodList{}, nil
			}
			return true, &v1.PodList{Items: []v1.Pod{pod}}, nil
		})
		return fakeClient, &calls
	}

	t.Run("returns pod once the job controller creates it", func(t *testing.T) {
		fakeClient, calls := newClient(2)
		got, err := waitForJobPod(fakeClient, job)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Name != pod.Name {
			t.Errorf("expected %s, got %s", pod.Name, got.Name)
		}
		if *calls != 3 {
			t.Errorf("expected 3 list calls, got %d", *calls)
		}
	})

	t.Run("returns last error when no pod appears", func(t *testing.T) {
		fakeClient, calls := newClient(100)
		if _, err := waitForJobPod(fakeClient, job); err == nil {
			t.Fatal("expected error, got nil")
		}
		if *calls != 3 {
			t.Errorf("expected 3 list calls, got %d", *calls)
		}
	})
}

func TestReadTail(t *testing.T) {
	tests := []struct {
		name  string
		input string
		max   int
		want  string
	}{
		{"shorter than limit", "hello", 10, "hello"},
		{"exactly at limit", "0123456789", 10, "0123456789"},
		{"longer than limit keeps the tail", "0123456789abcdef", 10, truncatedLogPrefix + "6789abcdef"},
		{"empty", "", 10, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// iotest.OneByteReader forces many small writes into the tail buffer.
			got, err := readTail(iotest.OneByteReader(strings.NewReader(tt.input)), tt.max)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("expected %q, got %q", tt.want, got)
			}
		})
	}

	t.Run("returns read error", func(t *testing.T) {
		if _, err := readTail(iotest.ErrReader(errors.New("stream broken")), 10); err == nil {
			t.Fatal("expected error, got nil")
		}
	})
}

func TestGetFinishedJobLogs(t *testing.T) {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default", UID: "test-uid"}}

	t.Run("returns logs of the job pod", func(t *testing.T) {
		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "test-job-abcde", Namespace: "default", Labels: map[string]string{searchLabel: "test-uid"}},
			Spec:       v1.PodSpec{Containers: []v1.Container{{Name: "main"}}},
			Status:     v1.PodStatus{Phase: v1.PodPending},
		}
		if got := getFinishedJobLogs(fake.NewSimpleClientset(pod), job, ""); got != "fake logs" {
			t.Errorf("expected fake logs, got %q", got)
		}
	})

	t.Run("returns empty logs when the pod is gone", func(t *testing.T) {
		if got := getFinishedJobLogs(fake.NewSimpleClientset(), job, ""); got != "" {
			t.Errorf("expected empty logs, got %q", got)
		}
	})
}
